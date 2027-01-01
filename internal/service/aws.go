package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cloudwatchtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// awsTimeout limits each check, including its retries.
const awsTimeout = 30 * time.Second

type backupKey struct{ ID, Secret string }

type awsClient struct {
	s3         *s3.Client
	cloudwatch *cloudwatch.Client
}

// newAWS uses endpoint, if there is one, instead of AWS.
func newAWS(region, endpoint string, key backupKey) awsClient {
	config := aws.Config{
		Region:      region,
		Credentials: credentials.NewStaticCredentialsProvider(key.ID, key.Secret, ""),
		Retryer: func() aws.Retryer {
			// A new key takes a few seconds to work everywhere. Until then AWS doesn't know it.
			r := retry.AddWithErrorCodes(retry.NewStandard(), "InvalidAccessKeyId")
			return retry.AddWithMaxBackoffDelay(retry.AddWithMaxAttempts(r, 7), 3*time.Second)
		},
	}
	if endpoint != "" {
		config.BaseEndpoint = &endpoint
	}
	return awsClient{
		s3.NewFromConfig(config, func(o *s3.Options) { o.UsePathStyle = endpoint != "" }),
		cloudwatch.NewFromConfig(config),
	}
}

func errorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

// allowed interprets the answer to a request about an object that doesn't exist. It only suits
// requests for which AWS checks the key first, so that it says "not found" only to a key that may do this.
func allowed(err error) (bool, error) {
	var res *awshttp.ResponseError
	switch {
	case err == nil:
		return true, nil
	case errorCode(err) == "AccessDenied":
		return false, nil
	case errors.As(err, &res) && res.HTTPStatusCode() == 404 && errorCode(err) != "NoSuchBucket":
		return true, nil
	}
	return false, err
}

// nowhere names an object that doesn't exist. It is never "config", which the backup key may read.
func nowhere() *string { return aws.String("rusticle-key-check-" + rand.Text()) }

// mayRead tries one byte of an object that exists, because AWS tells a key that may list the
// bucket that an object doesn't exist, even if the key may not read it.
func (c awsClient) mayRead(ctx context.Context, bucket, key string) (bool, error) {
	out, err := c.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key, Range: aws.String("bytes=0-0")})
	switch {
	case err == nil:
		out.Body.Close()
		return true, nil
	case errorCode(err) == "InvalidObjectState": // it may, but the object needs a thaw first
		return true, nil
	case errorCode(err) == "AccessDenied":
		return false, nil
	}
	return false, err
}

// mayDeleteVersions names a version, so even an allowed request adds no delete marker.
func (c awsClient) mayDeleteVersions(ctx context.Context, bucket string) (bool, error) {
	_, err := c.s3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: nowhere(), VersionId: aws.String("null")})
	return allowed(err)
}

func (c awsClient) mayThaw(ctx context.Context, bucket string) (bool, error) {
	_, err := c.s3.RestoreObject(ctx, &s3.RestoreObjectInput{Bucket: &bucket, Key: nowhere(), RestoreRequest: &types.RestoreRequest{
		Days: aws.Int32(1), GlacierJobParameters: &types.GlacierJobParameters{Tier: types.TierBulk},
	}})
	return allowed(err)
}

func (c awsClient) mayListBuckets(ctx context.Context) (bool, error) {
	_, err := c.s3.ListBuckets(ctx, &s3.ListBucketsInput{})
	return allowed(err)
}

// fault is why a check failed: detail belongs to the check, the rest to the whole page. Without
// a title, the check couldn't be tried yet, which is no problem.
type fault struct{ detail, title, advice string }

// connectionTest runs checks in order. None of them writes: a test object in a locked bucket
// couldn't be removed again. So a missing write permission may only show at the first backup.
type connectionTest struct {
	aws   awsClient
	block settingsBlock
	safe  string   // says what a failed test leaves unchanged
	found []string // what the buckets already hold
}

type check struct {
	name string
	run  func(*connectionTest, context.Context) *fault
}

var (
	commonChecks = []check{
		{"Read the settings block", func(*connectionTest, context.Context) *fault { return nil }}, // parsed before the test starts
		{"Reach the repositories on AWS", (*connectionTest).reach},
		{"Check the backup key is limited", (*connectionTest).limited},
	}
	// New repositories hold no archived data to try. Once Rusticle is in use, they aren't empty.
	setupChecks  = append(slices.Clone(commonChecks), check{"Confirm the repositories are new and empty", (*connectionTest).empty})
	storedChecks = append(slices.Clone(commonChecks), check{"Confirm it cannot read archived data", (*connectionTest).archived})
)

func (t *connectionTest) reach(ctx context.Context) *fault {
	list := func(bucket, content string) *fault {
		page, err := t.aws.s3.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket, MaxKeys: aws.Int32(1)})
		if err != nil {
			return t.fault(err, bucket)
		}
		if len(page.Contents) > 0 && !slices.Contains(t.found, content) {
			t.found = append(t.found, content)
		}
		return nil
	}
	for _, r := range t.block.Repositories {
		content := "a repository in " + classNames[r.Class]
		for _, bucket := range []string{r.Hot, r.Cold} {
			if f := list(bucket, content); f != nil {
				return f
			}
		}
	}
	return list(t.block.SettingsBucket, "a settings copy")
}

// limited tries what the backup key's policy forbids, on objects that don't exist. Changes to
// a bucket's own settings can't be tried without risk, so they aren't. Nor are changes to an
// object's lock or reads: AWS looks for the object first, so it says "not found" to every key.
func (t *connectionTest) limited(ctx context.Context) *fault {
	refuse := func(what, bucket string, may bool, err error) *fault {
		if err != nil {
			return t.fault(err, bucket)
		}
		if may {
			return t.tooPowerful(what)
		}
		return nil
	}
	may, err := t.aws.mayListBuckets(ctx)
	if f := refuse("see every bucket in the AWS account", "the AWS account", may, err); f != nil {
		return f
	}
	for _, bucket := range t.block.buckets() {
		may, err := t.aws.mayDeleteVersions(ctx, bucket)
		if f := refuse("permanently delete stored data", bucket, may, err); f != nil {
			return f
		}
	}
	for _, r := range t.block.Repositories {
		may, err := t.aws.mayThaw(ctx, r.Cold)
		if f := refuse("thaw archived data", r.Cold, may, err); f != nil {
			return f
		}
	}
	return nil
}

func (t *connectionTest) archived(ctx context.Context) *fault {
	tried := false
	for _, r := range t.block.Repositories {
		page, err := t.aws.s3.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &r.Cold, Prefix: aws.String("data/")})
		if err != nil {
			return t.fault(err, r.Cold)
		}
		// Empty objects stand for folders.
		n := slices.IndexFunc(page.Contents, func(o types.Object) bool { return aws.ToInt64(o.Size) > 0 })
		if n < 0 {
			continue
		}
		may, err := t.aws.mayRead(ctx, r.Cold, *page.Contents[n].Key)
		if err != nil {
			return t.fault(err, r.Cold)
		}
		if may {
			return t.tooPowerful("read archived data")
		}
		tried = true
	}
	if !tried {
		return &fault{detail: "There is no archived data to try yet. Test again after the first backup."}
	}
	return nil
}

func (t *connectionTest) empty(context.Context) *fault {
	if len(t.found) == 0 {
		return nil
	}
	return &fault{
		"AWS already holds " + strings.Join(t.found, ", ") + ".", "This storage is already in use",
		t.safe + " This version of Rusticle can only start with new, empty repositories. It can’t recover an earlier install or connect a repository you already have yet. Keep using the install that made this data, or paste the settings block of new storage.",
	}
}

func (t *connectionTest) tooPowerful(what string) *fault {
	return &fault{
		"This key can " + what + ", so it is not the backup key.", "This is not the backup key",
		t.safe + " A key that can " + what + " is too powerful to store here. Create the backup key with the command that Terraform printed, and never paste an AWS admin key.",
	}
}

func (t *connectionTest) wrongKey(detail string) *fault {
	return &fault{
		detail, "This key can’t use the repositories",
		t.safe + " Check that this is the backup key, created with the command that Terraform printed, and that the settings block is from the same AWS account. If both are right, run “terraform apply” again, then test again.",
	}
}

// fault explains an answer that no check expects.
func (t *connectionTest) fault(err error, bucket string) *fault {
	safe := t.safe + " "
	region := t.block.Region
	var res *awshttp.ResponseError
	switch code := errorCode(err); code {
	case "InvalidAccessKeyId":
		return &fault{"AWS does not know this key ID.", "AWS does not know this key",
			safe + "Check the backup key ID for a typo, and that the key was not deleted. If you created it just now, wait a minute, then test again."}
	case "SignatureDoesNotMatch":
		return &fault{"The secret key does not belong to this key ID.", "The secret key is wrong",
			safe + "Paste the backup secret key again. AWS shows it only once, so if you no longer have it, delete this key and create a new one."}
	case "RequestTimeTooSkewed":
		return &fault{"The clock of this NAS is wrong.", "The clock of this NAS is wrong",
			safe + "AWS refuses requests when the time is more than 15 minutes off. Set the clock of the NAS, or turn on time synchronization, then test again."}
	case "NoSuchBucket":
		return &fault{"The bucket " + bucket + " does not exist.", "A bucket is missing",
			safe + "Check that “terraform apply” finished, print the settings block again and paste it here."}
	case "PermanentRedirect", "AuthorizationHeaderMalformed", "IllegalLocationConstraintException":
		return &fault{"The bucket " + bucket + " is not in " + region + ".", "The region is wrong",
			safe + "Print the settings block again with “terraform output -raw settings_block” and paste it here."}
	case "AccessDenied", "AllAccessDisabled", "AccountProblem":
		return t.wrongKey("AWS does not let this key use " + bucket + ".")
	default:
		if errors.As(err, &res) && res.HTTPStatusCode() > 0 {
			if code == "" {
				code = fmt.Sprintf("HTTP status %d", res.HTTPStatusCode())
			}
			return &fault{"AWS answered with an error: " + code + ".", "AWS could not answer",
				safe + "Wait a few minutes, then test again."}
		}
		detail := "This NAS could not connect to AWS in " + region + "."
		if errors.Is(err, context.DeadlineExceeded) {
			detail = fmt.Sprintf("No answer from AWS in %s after %.0f seconds.", region, awsTimeout.Seconds())
		}
		return &fault{detail, "Could not reach AWS",
			safe + "Check that this NAS can reach the internet and that the region in the settings block is right, then test again."}
	}
}

// limit is a value that AWS enforces. A failed read keeps the last known one.
type limit struct {
	Values []int      `json:"values"`
	ReadAt *time.Time `json:"readAt"`
	Failed bool       `json:"failed"`
}

// readLimits returns the values by name. Those that can't be read are left out, with the reason in err.
func (c awsClient) readLimits(ctx context.Context, block settingsBlock) (values map[string][]int, err error) {
	values = map[string][]int{}
	var lock, recovery []int
	for _, r := range block.Repositories {
		out, e := c.s3.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: &r.Cold})
		if e != nil {
			err = errors.Join(err, e)
		} else if o := out.ObjectLockConfiguration; o != nil && o.Rule != nil && o.Rule.DefaultRetention != nil && o.Rule.DefaultRetention.Days != nil {
			lock = append(lock, int(*o.Rule.DefaultRetention.Days))
		}
		rules, e := c.s3.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: &r.Cold})
		if e != nil {
			err = errors.Join(err, e)
			continue
		}
		for _, rule := range rules.Rules {
			if n := rule.NoncurrentVersionExpiration; rule.Status == types.ExpirationStatusEnabled && n != nil && n.NoncurrentDays != nil {
				recovery = append(recovery, int(*n.NoncurrentDays))
				break
			}
		}
	}
	// One for each repository, or none.
	if len(lock) == len(block.Repositories) {
		values["lockDays"] = lock
	}
	if len(recovery) == len(block.Repositories) {
		values["recoveryDays"] = recovery
	}
	alarms, e := c.cloudwatch.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: alarmNames})
	if e != nil {
		return values, errors.Join(err, e)
	}
	// Without an alarm, nothing would fire. The numbers are 0 for no and 1 for yes.
	values["missedBackupAlarm"] = []int{0, 0}
	topic := ""
	for _, a := range alarms.MetricAlarms {
		alerts := slices.IndexFunc(a.AlarmActions, isAlertTopic)
		if alerts >= 0 {
			topic = a.AlarmActions[alerts]
		}
		hours := int(aws.ToInt32(a.Period)) * int(aws.ToInt32(a.EvaluationPeriods)) / 3600
		if aws.ToString(a.AlarmName) == "rusticle-missed-backup" {
			values["missedBackupHours"] = []int{hours}
			if alerts >= 0 && aws.ToBool(a.ActionsEnabled) {
				values["missedBackupAlarm"][0] = 1
			}
			if a.StateValue == cloudwatchtypes.StateValueAlarm {
				values["missedBackupAlarm"][1] = 1
			}
		} else {
			values["massDeletion"] = []int{int(aws.ToFloat64(a.Threshold)), hours}
		}
	}
	if topic == "" {
		return values, errors.Join(err, errNoTopic)
	}
	confirmed, pending, e := c.subscriptions(ctx, topic)
	if e != nil {
		return values, errors.Join(err, e)
	}
	values["alertAddresses"] = []int{confirmed, pending}
	return values, err
}

// The names are in terraform/alerts.tf, and the topic's in terraform/keys.tf.
var alarmNames = []string{"rusticle-missed-backup", "rusticle-mass-deletion"}

const alertTopicName = "rusticle-alerts"

func isAlertTopic(arn string) bool { return strings.HasSuffix(arn, ":"+alertTopicName) }

var errNoTopic = errors.New("AWS has no alarm that names the alert topic. Run “terraform apply” again.")

// alertTopic asks AWS where its own alarms send their alerts, because settings blocks don't name the topic.
func (c awsClient) alertTopic(ctx context.Context) (arn string, err error) {
	alarms, err := c.cloudwatch.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: alarmNames})
	if err != nil {
		return "", err
	}
	for _, a := range alarms.MetricAlarms {
		if n := slices.IndexFunc(a.AlarmActions, isAlertTopic); n >= 0 {
			return a.AlarmActions[n], nil
		}
	}
	return "", errNoTopic
}

// snsAddress derives the server from CloudWatch's, because no installed package knows it. Some regions
// have another domain.
func (c awsClient) snsAddress(ctx context.Context) (string, error) {
	o := c.cloudwatch.Options()
	server, err := o.EndpointResolverV2.ResolveEndpoint(ctx, cloudwatch.EndpointParameters{Region: &o.Region, Endpoint: o.BaseEndpoint}.WithDefaults())
	return strings.Replace(server.URI.String(), "//monitoring.", "//sns.", 1), err
}

// publish sends an email through a topic.
func (c awsClient) publish(ctx context.Context, topic, subject, text string) error {
	return c.sns(ctx, url.Values{"Action": {"Publish"}, "TopicArn": {topic}, "Subject": {subject}, "Message": {text}}, nil)
}

// subscriptions counts the addresses of a topic. The backup key may not list them, so they have no names.
func (c awsClient) subscriptions(ctx context.Context, topic string) (confirmed, pending int, err error) {
	var answer struct {
		Attributes []struct {
			Key   string `xml:"key"`
			Value string `xml:"value"`
		} `xml:"GetTopicAttributesResult>Attributes>entry"`
	}
	if err := c.sns(ctx, url.Values{"Action": {"GetTopicAttributes"}, "TopicArn": {topic}}, &answer); err != nil {
		return 0, 0, err
	}
	counts := map[string]string{}
	for _, a := range answer.Attributes {
		counts[a.Key] = a.Value
	}
	confirmed, err = strconv.Atoi(counts["SubscriptionsConfirmed"])
	pending, e := strconv.Atoi(counts["SubscriptionsPending"])
	return confirmed, pending, errors.Join(err, e)
}

// sns makes a request and reads the XML answer. The two requests do without AWS's SNS package.
func (c awsClient) sns(ctx context.Context, values url.Values, answer any) error {
	o := c.cloudwatch.Options()
	address, err := c.snsAddress(ctx)
	if err != nil {
		return err
	}
	key, err := o.Credentials.Retrieve(ctx)
	if err != nil {
		return err
	}
	values.Set("Version", "2010-03-31")
	form := values.Encode()
	req, err := http.NewRequestWithContext(ctx, "POST", address+"/", strings.NewReader(form))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hash := sha256.Sum256([]byte(form))
	if err := v4.NewSigner().SignHTTP(ctx, key, req, hex.EncodeToString(hash[:]), "sns", o.Region, time.Now()); err != nil {
		return err
	}
	res, err := direct.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body := xml.NewDecoder(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode == http.StatusOK {
		if answer == nil {
			return nil
		}
		return body.Decode(answer)
	}
	var refusal struct {
		Code string `xml:"Error>Code"`
	}
	body.Decode(&refusal)
	return &smithy.GenericAPIError{Code: cmp.Or(refusal.Code, fmt.Sprintf("HTTP status %d", res.StatusCode))}
}
