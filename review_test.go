package main

import (
	"strings"
	"testing"
)

func TestReviewDecisions(t *testing.T) {
	a := testApp(t)
	as, _ := a.st.ensureAsset("box", "linux", "Ubuntu", "internal", "")
	a.st.ObserveDrift(as, []string{"port"}, []Drift{{"port", "tcp/22", "Listening on TCP 22"}})
	items := []Drift{{"port", "tcp/22", "Listening on TCP 22"}, {"port", "tcp/8080", "Listening on TCP 8080 (x)"}, {"port", "udp/9", "Listening on UDP 9"}, {"port", "tcp/1", "Listening on TCP 1"}}
	a.st.ObserveDrift(as, []string{"port"}, items)
	r := a.st.reviewItems()
	if len(r) != 3 {
		t.Fatalf("review: %+v", r)
	}
	id := func(key string) int64 {
		for _, x := range a.st.reviewItems() {
			if x.Key == key {
				return x.ID
			}
		}
		return 0
	}
	if err := a.st.decideReview(id("tcp/8080"), "flag", "check with Jared"); err != nil {
		t.Fatal(err)
	}
	if r := a.st.reviewItems(); !r[0].Flagged || r[0].Key != "tcp/8080" || r[0].Note != "check with Jared" {
		t.Fatalf("flagged item should lead: %+v", r[0])
	}
	if err := a.st.decideReview(id("udp/9"), "ignore", "discard service, harmless"); err != nil {
		t.Fatal(err)
	}
	if err := a.st.decideReview(id("tcp/1"), "accept", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.st.decideReview(id("tcp/8080"), "nope", ""); err == nil {
		t.Fatal("took a bad decision")
	}
	// decided items stay decided on the next report
	a.st.ObserveDrift(as, []string{"port"}, items)
	if r := a.st.reviewItems(); len(r) != 1 || r[0].Key != "tcp/8080" {
		t.Fatalf("after decisions: %+v", r)
	}
	ig := a.st.ignoredFor(as.ID)
	if len(ig) != 1 || ig[0].Note != "discard service, harmless" {
		t.Fatalf("ignored: %+v", ig)
	}
	var n int
	_ = a.st.db.QueryRow(`SELECT count(*) FROM review_log`).Scan(&n)
	if n != 3 {
		t.Fatalf("log has %d decisions", n)
	}
	d := a.st.reviewDetail(a.st.reviewItems()[0])
	if !strings.Contains(d, "box: Listening on TCP 8080") || !strings.Contains(d, "Note: check with Jared") {
		t.Fatalf("detail: %s", d)
	}
}
