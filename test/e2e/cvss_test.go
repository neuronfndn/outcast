package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCVSS(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy").machine("amy")
	r := "/" + amy.newRepo("kelp", "public")
	sec := r + "/security"
	report := func(more ...string) page {
		return amy.post(sec, append([]string{"title", "Hole", "details", "x"}, more...)...)
	}
	answers := []string{"rate", "cvss", "cvss_AV", "N", "cvss_AC", "L", "cvss_PR", "N", "cvss_UI", "N", "cvss_S", "U", "cvss_C", "N", "cvss_I", "N", "cvss_A", "H"}

	amy.get(sec+"/new").want(t, 200, "Attack vector", `value="cvss" checked`)
	one := report(answers...).want(t, 200, "High 7.5", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H", `<option value="H" selected>High: all of it`).path
	amy.get(sec).want(t, 200, "High 7.5")

	report(answers[:6]...).want(t, 422, "Answer all 8")
	report("rate", "cvss", "cvss_AV", "N/X:<b>").want(t, 422)
	report(append(answers[:16:16], "cvss_A", "N")...).want(t, 422, "scores 0")
	report("rate", "vector", "vector", "CVSS:3.1/<script>").want(t, 422, "not a CVSS")
	// What was not chosen does not count.
	report("rate", "vector", "vector", "", "severity", "high").want(t, 200, "Not rated")
	report("rate", "hand", "vector", "CVSS:3.1/x", "severity", "low").want(t, 200, "Low</span>")

	osv := func() (o struct {
		Severity []struct{ Type, Score string }
	}) {
		t.Helper()
		if err := json.Unmarshal([]byte(c.browser().get(one+".json").want(t, 200).body), &o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	amy.post(one+"/publish").want(t, 200)
	if o := osv(); len(o.Severity) != 1 || o.Severity[0].Type != "CVSS_V3" || !strings.HasPrefix(o.Severity[0].Score, "CVSS:3.1/") {
		t.Errorf("scanners get %+v", o)
	}
	const v4 = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N"
	amy.post(one+"/edit", "title", "Hole", "details", "x", "rate", "vector", "vector", v4).want(t, 200, "Critical 9.3", `value="vector" checked`)
	if o := osv(); len(o.Severity) != 1 || o.Severity[0].Type != "CVSS_V4" || o.Severity[0].Score != v4 {
		t.Errorf("scanners get %+v", o)
	}
	amy.post(one+"/edit", "title", "Hole", "details", "x", "rate", "cvss").want(t, 422, "needs a severity")
	if p := amy.post(one+"/edit", "title", "Hole", "details", "x", "rate", "hand", "severity", "moderate").want(t, 200, "Moderate</span>"); strings.Contains(p.body, "How it was scored") {
		t.Error("an old score stayed")
	}
	if o := osv(); len(o.Severity) != 0 {
		t.Errorf("scanners get %+v", o)
	}

	// The preview.
	amy.get("/-/cvss?rate=vector&vector="+v4).want(t, 200, "Critical, 9.3 of 10")
	if p := amy.get("/-/cvss?rate=vector&vector=<script>").want(t, 200, "not a CVSS"); strings.Contains(p.body, "<script>") {
		t.Error("the preview repeats what it got")
	}
}
