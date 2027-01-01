package service_test

import (
	"bytes"
	"cmp"
	"crypto/md5"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go/encoding/cbor"
)

// standIn answers like AWS does for one key. Every bucket name says what the bucket is for:
// it ends in "hot", "cold" or "settings". Any request that would change something fails the test.
type standIn struct {
	*httptest.Server
	mu       sync.Mutex
	extra    []string          // actions the key may do besides those of the backup key, with a bucket, as in "Read example-ir-cold"
	refused  []string          // the same, for actions taken away
	errors   []string          // codes of the next answers, one each
	holds    map[string]string // an object in a bucket
	missing  string            // a bucket that doesn't exist
	key      string            // the ID of the only key that works, or empty if any does
	before   func(*http.Request)
	requests []string
	calls    int    // everything that was asked
	topic    string // where the alarms send their alerts
	emails   []email

	// The missed-backup alarm. By default, it is on and doesn't fire.
	alarmOff, noAlarm, firing bool
	window                    uint64 // in hours
	alarmReads                int
	confirmed, pending        int               // addresses for AWS's alerts
	stored                    map[string][]byte // by path. Unless it is nil, the buckets really store what rustic sends
	drops                     bool              // new data gets an error after which rustic tries again
	denies                    bool              // the same data is refused for good instead
	drop                      int               // how often either happened
	settings                  settingsObject
}

// settingsObject is the settings copy in the settings bucket, where the key may read and write it.
type settingsObject struct {
	data     []byte // nil if there is none
	saves    int    // that arrived
	refuses  string // the code that every request gets
	conflict bool   // the next save gets a 409, as if another one was made at the same moment
	loses    int    // how many answers to saves that arrived get lost
}

func (o settingsObject) etag() string { return fmt.Sprintf(`"%x"`, md5.Sum(o.data)) }

// answer enforces If-Match and If-None-Match the way S3 does, also with the codes it uses.
func (o *settingsObject) answer(t *testing.T, w http.ResponseWriter, r *http.Request, fail func(int, string)) {
	match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
	switch {
	case o.refuses != "":
		fail(403, o.refuses)
	case r.Method == "GET" && o.data == nil, r.Method == "PUT" && match != "" && o.data == nil:
		fail(404, "NoSuchKey")
	case r.Method == "GET":
		w.Header().Set("ETag", o.etag())
		w.Write(o.data)
	case r.Method != "PUT" || (match == "") == (none != "*"):
		t.Errorf("%s of the settings copy with If-Match %q and If-None-Match %q", r.Method, match, none)
		fail(400, "BadRequest")
	case o.conflict:
		o.conflict = false
		fail(409, "ConditionalRequestConflict")
	case match != "" && match != o.etag() || none != "" && o.data != nil:
		fail(412, "PreconditionFailed")
	default:
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		o.data = data
		o.saves++
		if o.loses > 0 {
			o.loses--
			fail(500, "InternalError")
			return
		}
		w.Header().Set("ETag", o.etag())
	}
}

// email is what was published to the alert topic.
type email struct{ topic, subject, text string }

const alertTopic = "arn:aws:sns:eu-north-1:123456789012:rusticle-alerts"

func startStandIn(t *testing.T) *standIn {
	a := &standIn{holds: map[string]string{}, topic: alertTopic, window: 30, confirmed: 1}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.answer(t, w, r) }))
	t.Cleanup(a.Close)
	return a
}

// set changes how the stand-in answers from now on.
func (a *standIn) set(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
}

// signedWith says which key a request was made with.
func signedWith(r *http.Request, key string) bool {
	return strings.Contains(r.Header.Get("Authorization"), "Credential="+key+"/")
}

func (a *standIn) answer(t *testing.T, w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	before := a.before
	a.mu.Unlock()
	if before != nil {
		before(r)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	q := r.URL.Query()
	fail := func(status int, code string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		fmt.Fprintf(w, "<Error><Code>%s</Code><Message>from the stand-in</Message></Error>", code)
	}
	if a.key != "" && !signedWith(r, a.key) {
		t.Errorf("%s %s was made with a key that is no longer valid", r.Method, r.URL)
		fail(403, "InvalidAccessKeyId")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/operation/DescribeAlarms") {
		a.describeAlarms(w)
		return
	}
	if r.Method == "POST" && r.URL.Path == "/" {
		a.publish(t, w, r)
		return
	}
	if strings.HasSuffix(bucket, "settings") && key == "settings" {
		a.settings.answer(t, w, r, fail)
		return
	}
	var action string
	switch {
	case r.Method == "GET" && bucket == "":
		action = "ListBuckets"
	case r.Method == "GET" && key == "" && q.Has("object-lock"):
		action = "ReadLock"
	case r.Method == "GET" && key == "" && q.Has("lifecycle"):
		action = "ReadLifecycle"
	case r.Method == "GET" && key == "":
		action = "List"
	case r.Method == "GET":
		action = "Read"
	case r.Method == "DELETE" && q.Has("versionId"):
		action = "DeleteVersion"
	case r.Method == "POST" && q.Has("restore"):
		action = "Thaw"
	case r.Method == "PUT" && q.Has("retention"):
		action = "Unlock"
	}
	if a.stored != nil && bucket != "" {
		a.store(t, w, r, fail)
		return
	}
	if key == "config" || strings.HasPrefix(key, "data/") && action != "Read" || action == "" {
		t.Errorf("%s %s could touch stored data", r.Method, r.URL)
		fail(400, "BadRequest")
		return
	}
	request := strings.TrimSpace(action + " " + bucket)
	a.requests = append(a.requests, request)
	if len(a.errors) > 0 {
		code := a.errors[0]
		a.errors = a.errors[1:]
		fail(403, code)
		return
	}
	if bucket != "" && bucket == a.missing {
		fail(404, "NoSuchBucket")
		return
	}
	// For these, AWS looks for the object before it checks the key, so even a denied key gets this.
	if (action == "Unlock" || action == "Read") && (key == "" || a.holds[bucket] != key) {
		fail(404, "NoSuchKey")
		return
	}
	may := action == "List" || action == "ReadLifecycle" || action == "ReadLock" && strings.HasSuffix(bucket, "cold") ||
		action == "Read" && !strings.HasSuffix(bucket, "cold")
	if slices.Contains(a.refused, request) || !may && !slices.Contains(a.extra, request) {
		fail(403, "AccessDenied")
		return
	}
	switch action {
	case "List":
		contents := ""
		if object := a.holds[bucket]; object != "" && strings.HasPrefix(object, q.Get("prefix")) {
			contents = "<Contents><Key>" + object + "</Key><Size>1</Size></Contents>"
		}
		fmt.Fprintf(w, "<ListBucketResult><Name>%s</Name>%s</ListBucketResult>", bucket, contents)
	case "ListBuckets":
		fmt.Fprint(w, "<ListAllMyBucketsResult><Buckets></Buckets></ListAllMyBucketsResult>")
	case "DeleteVersion":
		w.WriteHeader(204)
	case "Read":
		if r.Header.Get("Range") != "bytes=0-0" {
			t.Errorf("reads all of %s, want one byte", r.URL)
		}
		if strings.HasSuffix(bucket, "cold") && !strings.Contains(bucket, "-ir-") {
			fail(403, "InvalidObjectState") // archived, so it needs a thaw first
			return
		}
		w.WriteHeader(206)
		fmt.Fprint(w, "x")
	case "ReadLock":
		days := 90
		if strings.Contains(bucket, "-da-") {
			days = 180
		}
		fmt.Fprintf(w, "<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>GOVERNANCE</Mode><Days>%d</Days></DefaultRetention></Rule></ObjectLockConfiguration>", days)
	case "ReadLifecycle":
		fmt.Fprint(w, "<LifecycleConfiguration><Rule><ID>recovery-window</ID><Status>Enabled</Status><Filter></Filter><NoncurrentVersionExpiration><NoncurrentDays>60</NoncurrentDays></NoncurrentVersionExpiration></Rule></LifecycleConfiguration>")
	default:
		fail(404, "NoSuchKey")
	}
}

func (a *standIn) dropped() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drop
}

func (a *standIn) store(t *testing.T, w http.ResponseWriter, r *http.Request, fail func(int, string)) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch data, found := a.stored[r.URL.Path]; {
	case r.Method == "PUT" && a.drops && strings.HasPrefix(key, "data/") && r.ContentLength > 0: // the rest are folders
		a.drop++
		io.Copy(io.Discard, r.Body)
		if a.denies {
			fail(403, "AccessDenied")
			return
		}
		fail(503, "ServiceUnavailable")
	case r.Method == "PUT":
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		a.stored[r.URL.Path] = data
	case key == "":
		fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
		for path, data := range a.stored {
			if name, in := strings.CutPrefix(path, "/"+bucket+"/"); in && strings.HasPrefix(name, r.URL.Query().Get("prefix")) {
				fmt.Fprintf(w, "<Contents><Key>%s</Key><LastModified>2030-01-01T00:00:00.000Z</LastModified><Size>%d</Size></Contents>", name, len(data))
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
	case !found:
		fail(404, "NoSuchKey")
	default:
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}

func (a *standIn) describeAlarms(w http.ResponseWriter) {
	a.alarmReads++
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.Header().Set("Content-Type", "application/cbor")
	if slices.Contains(a.refused, "DescribeAlarms") {
		w.WriteHeader(403)
		w.Write(cbor.Encode(cbor.Map{"__type": cbor.String("AccessDenied")}))
		return
	}
	alarm := func(name string, period, periods, threshold uint64) cbor.Value {
		return cbor.Map{"AlarmName": cbor.String(name), "Period": cbor.Uint(period), "EvaluationPeriods": cbor.Uint(periods), "Threshold": cbor.Float64(threshold),
			"AlarmActions": cbor.List{cbor.String("arn:aws:sns:eu-north-1:123456789012:something-else"), cbor.String(a.topic)}}
	}
	deletions, missed := alarm("rusticle-mass-deletion", 86400, 1, 400), alarm("rusticle-missed-backup", 3600, a.window, 1).(cbor.Map)
	missed["ActionsEnabled"], missed["StateValue"] = cbor.Bool(!a.alarmOff), cbor.String("OK")
	if a.firing {
		missed["StateValue"] = cbor.String("ALARM")
	}
	alarms := cbor.List{deletions, missed}
	if a.noAlarm {
		alarms = alarms[:1]
	}
	w.Write(cbor.Encode(cbor.Map{"MetricAlarms": alarms}))
}

func (a *standIn) publish(t *testing.T, w http.ResponseWriter, r *http.Request) {
	reads := r.FormValue("Action") == "GetTopicAttributes" // also with a new key that is being tested
	if !reads && !signedWith(r, cmp.Or(a.key, backupKeyID)) || !strings.Contains(r.Header.Get("Authorization"), "/eu-north-1/sns/aws4_request") {
		t.Errorf("signature = %q", r.Header.Get("Authorization"))
	}
	if reads && r.FormValue("Version") == "2010-03-31" && r.FormValue("TopicArn") == alertTopic {
		if slices.Contains(a.refused, "GetTopicAttributes") {
			w.WriteHeader(403)
			fmt.Fprint(w, `<ErrorResponse xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><Error><Type>Sender</Type><Code>AuthorizationError</Code></Error></ErrorResponse>`)
			return
		}
		fmt.Fprintf(w, `<GetTopicAttributesResponse xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><GetTopicAttributesResult><Attributes>
			<entry><key>TopicArn</key><value>%s</value></entry>
			<entry><key>SubscriptionsPending</key><value>%d</value></entry>
			<entry><key>SubscriptionsConfirmed</key><value>%d</value></entry></Attributes></GetTopicAttributesResult></GetTopicAttributesResponse>`, alertTopic, a.pending, a.confirmed)
		return
	}
	e := email{r.FormValue("TopicArn"), r.FormValue("Subject"), r.FormValue("Message")}
	if r.FormValue("Action") != "Publish" || r.FormValue("Version") != "2010-03-31" || e.text == "" {
		t.Errorf("request = %v", r.Form)
	}
	if e.subject == "" || len(e.subject) >= 100 || strings.ContainsFunc(e.subject, func(c rune) bool { return c < ' ' || c > '~' }) {
		t.Errorf("AWS refuses the subject %q", e.subject)
	}
	if slices.Contains(a.refused, "Publish") || e.topic != alertTopic {
		w.WriteHeader(403)
		fmt.Fprint(w, `<ErrorResponse xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><Error><Type>Sender</Type><Code>AuthorizationError</Code><Message>from the stand-in</Message></Error></ErrorResponse>`)
		return
	}
	a.emails = append(a.emails, e)
	fmt.Fprint(w, `<PublishResponse xmlns="http://sns.amazonaws.com/doc/2010-03-31/"><PublishResult><MessageId>1</MessageId></PublishResult></PublishResponse>`)
}
