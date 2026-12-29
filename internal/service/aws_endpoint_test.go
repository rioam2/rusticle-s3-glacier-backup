package service

import "testing"

// Tests elsewhere use a stand-in for AWS, so they never see the real address.
func TestAlertsGoToTheServerOfTheRegion(t *testing.T) {
	t.Parallel()
	for region, want := range map[string]string{
		"eu-north-1":    "https://sns.eu-north-1.amazonaws.com",
		"us-gov-west-1": "https://sns.us-gov-west-1.amazonaws.com",
		"cn-north-1":    "https://sns.cn-north-1.amazonaws.com.cn",
	} {
		if got, err := newAWS(region, "", backupKey{}).snsAddress(t.Context()); err != nil || got != want {
			t.Errorf("%s = %q, %v, want %q", region, got, err, want)
		}
	}
}
