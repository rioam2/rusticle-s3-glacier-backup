package service_test

import (
	"strings"
	"testing"
)

type uploadLimit struct {
	Mbit *int `json:"mbit"`
}

func (i *instance) uploadLimit(t *testing.T) (l uploadLimit) {
	t.Helper()
	if status := i.api(t, "GET", "/api/upload-limit", nil, &l); status != 200 {
		t.Fatalf("upload limit = %d", status)
	}
	return l
}

func TestOneUploadLimitAppliesFromTheNextRun(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, s, o, l := launchAlerting(t, startStandIn(t), c, wait, "A", "B")
	if limit := i.uploadLimit(t); limit.Mbit != nil {
		t.Errorf("at first, the limit is %d", *limit.Mbit)
	}
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	i.queue(t, 2)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	if status := i.api(t, "PUT", "/api/upload-limit", uploadLimit{new(20)}, nil); status != 204 {
		t.Fatalf("set the limit = %d", status)
	}
	if profile := l.profile(t); strings.Contains(profile, "throttle") {
		t.Errorf("the limit reached the backup that runs:\n%s", profile)
	}
	release()
	i.finish(t, id)
	waitFor(t, "B to start", func() bool { return len(i.runsOf(t, 2)) == 1 })
	// 20 megabits are 2.5 million bytes. The plan that waited is limited too, and so is each one after a restart.
	const want = "\nchecksum_algorithm = \"crc32c\"\nthrottle = \"2500000B,64MiB\"\n"
	if r := i.finish(t, id+1); r.Result != "succeeded" || !strings.Contains(l.profile(t), want) {
		t.Errorf("run = %+v with the profile\n%s", r, l.profile(t))
	}
	if _, text := i.runLog(t, id+1); !strings.Contains(text, "It uploads at most 20 Mbit/s\n") {
		t.Errorf("log =\n%s", text)
	}
	i, _ = restart(t, s, o, c, 0)
	if limit := i.uploadLimit(t); limit.Mbit == nil || *limit.Mbit != 20 {
		t.Errorf("limit after a restart = %v", limit.Mbit)
	}
	i.api(t, "PUT", "/api/upload-limit", uploadLimit{}, nil)
	if limit := i.uploadLimit(t); limit.Mbit != nil {
		t.Errorf("it is still %d after it was turned off", *limit.Mbit)
	}
	if r := i.backUp(t, 1); r.Result != "succeeded" || strings.Contains(l.profile(t), "throttle") {
		t.Errorf("run = %+v with the profile\n%s", r, l.profile(t))
	}
}

func TestUnusableUploadLimitsAreRefused(t *testing.T) {
	t.Parallel()
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	for _, unusable := range []any{0, -5, 10001, 2.5, "20"} {
		var a planAnswer
		if status := i.api(t, "PUT", "/api/upload-limit", map[string]any{"mbit": unusable}, &a); status != 400 || a.Error == "" {
			t.Errorf("%v = %d %+v", unusable, status, a)
		}
	}
	if limit := i.uploadLimit(t); limit.Mbit != nil {
		t.Errorf("limit = %d", *limit.Mbit)
	}
}
