package advisory

import (
	"strings"
	"testing"
)

func TestRate(t *testing.T) {
	for _, x := range []struct {
		vector   string
		score    float64
		severity string
	}{
		// Published scores of known problems.
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:C/C:H/I:H/A:H", 10, "critical"}, // CVE-2021-44228
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N", 7.5, "high"},    // CVE-2014-0160
		{"CVSS:3.1/AV:L/AC:L/PR:L/UI:N/S:U/C:H/I:H/A:H", 7.8, "high"},    // CVE-2021-3156
		{"CVSS:3.1/AV:N/AC:L/PR:N/UI:R/S:C/C:L/I:L/A:N", 6.1, "moderate"},
		{"CVSS:3.1/AV:P/AC:H/PR:H/UI:R/S:U/C:L/I:N/A:N", 1.6, "low"},
		{" CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H ", 10, "critical"},
		{"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:N/SI:N/SA:N", 9.3, "critical"},
		{"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:H/SC:N/SI:N/SA:N", 8.7, "high"},
	} {
		r, err := Rate(x.vector)
		if err != nil || r.Score != x.score || r.Severity != x.severity || r.Vector != strings.TrimSpace(x.vector) {
			t.Errorf("%s: got %+v, %v", x.vector, r, err)
		}
	}
	for _, bad := range []string{
		"", "high", "CVSS:3.1/", "CVSS:4.0/", "CVSS:3.1/AV:N", "CVSS:2.0/AV:N/AC:L/Au:N/C:P/I:P/A:P", "AV:N/AC:L/Au:N/C:P/I:P/A:P",
		"CVSS:3.1/AV:X/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N", "CVSS:3.1/AV:N/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N",
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N/<b>:x", "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:N",
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N" + strings.Repeat("/", 400),
	} {
		if r, err := Rate(bad); err == nil {
			t.Errorf("%q was accepted as %+v", bad, r)
		}
	}
}

// Every combination of answers has to give a vector that scores and reads back.
func TestQuestions(t *testing.T) {
	pick := map[string]string{}
	n := 0
	var walk func(i int)
	walk = func(i int) {
		if i < len(Questions) {
			for _, a := range Questions[i].Answers {
				pick[Questions[i].Key] = a.Key
				walk(i + 1)
			}
			return
		}
		n++
		v, err := VectorOf(func(k string) string { return pick[k] })
		if err != nil {
			t.Fatal(err)
		}
		r, err := Rate(v)
		if harmless := pick["C"]+pick["I"]+pick["A"] == "NNN"; harmless != (err != nil) {
			t.Fatalf("%s: %+v, %v", v, r, err)
		}
		got := Answers(v)
		for k, a := range pick {
			if got[k] != a {
				t.Fatalf("%s reads back as %v", v, got)
			}
		}
	}
	walk(0)
	if n != 2592 {
		t.Errorf("%d combinations", n)
	}
	if _, err := VectorOf(func(k string) string { return map[string]string{"AV": "N"}[k] }); err == nil {
		t.Error("one answer was enough")
	}
	if v, err := VectorOf(func(string) string { return "" }); v != "" || err != nil {
		t.Errorf("no answers: %q, %v", v, err)
	}
	if Answers("CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N/E:P") != nil {
		t.Error("answers would lose a part of the vector")
	}
}
