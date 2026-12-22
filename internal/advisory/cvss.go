package advisory

import (
	"math"
	"strings"

	cvss31 "github.com/pandatix/go-cvss/31"
	cvss40 "github.com/pandatix/go-cvss/40"

	"github.com/neuronfndn/outcast/internal/fail"
)

// The Common Vulnerability Scoring System, https://www.first.org/cvss/. People
// answer the questions of version 3.1, which most scores still use, or paste a
// vector of 3.1 or 4.0 from another calculator.

const (
	cvss3 = "CVSS:3.1/"
	cvss4 = "CVSS:4.0/"

	maxVector = 400
)

// Question is a base metric of CVSS 3.1.
type Question struct {
	Key, Name, Ask string
	Answers        []Answer
}

type Answer struct{ Key, Name, About string }

var harm = []Answer{{"H", "High", "all of it, or what matters most"}, {"L", "Low", "some of it"}, {"N", "None", ""}}

var Questions = []Question{
	{"AV", "Attack vector", "From where can someone attack?", []Answer{{"N", "Network", "from anywhere"}, {"A", "Adjacent", "from the same network"}, {"L", "Local", "with an account or a file on the machine"}, {"P", "Physical", "by touching the device"}}},
	{"AC", "Attack complexity", "Does it work every time?", []Answer{{"L", "Low", "yes"}, {"H", "High", "only under conditions they cannot control"}}},
	{"PR", "Privileges required", "Which rights do they need first?", []Answer{{"N", "None", ""}, {"L", "Low", "those of a normal user"}, {"H", "High", "those of an admin"}}},
	{"UI", "User interaction", "Does someone else have to do something?", []Answer{{"N", "None", ""}, {"R", "Required", "such as opening a link"}}},
	{"S", "Scope", "Does it reach beyond the vulnerable part?", []Answer{{"U", "Unchanged", "no"}, {"C", "Changed", "yes, such as out of a sandbox"}}},
	{"C", "Confidentiality", "How much can they read?", harm},
	{"I", "Integrity", "How much can they change?", harm},
	{"A", "Availability", "How much can they take down?", harm},
}

// VectorOf makes a vector from the answers. Without any answer it is empty.
func VectorOf(answer func(key string) string) (string, error) {
	var b strings.Builder
	n := 0
	for _, q := range Questions {
		if a := answer(q.Key); a != "" {
			n++
			b.WriteString("/" + q.Key + ":" + a)
		}
	}
	if n == 0 {
		return "", nil
	}
	if n < len(Questions) {
		return "", fail.Invalidf("Answer all %d CVSS questions, or none of them.", len(Questions))
	}
	return cvss3[:len(cvss3)-1] + b.String(), nil
}

// Answers returns the answers in a vector, or nil if it holds more or other
// things than our questions.
func Answers(vector string) map[string]string {
	rest, ok := strings.CutPrefix(vector, cvss3)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for m := range strings.SplitSeq(rest, "/") {
		k, v, _ := strings.Cut(m, ":")
		out[k] = v
	}
	for _, q := range Questions {
		if out[q.Key] == "" {
			return nil
		}
	}
	if len(out) != len(Questions) {
		return nil
	}
	return out
}

// Rating is what a vector says.
type Rating struct {
	Vector   string // in the usual order
	Score    float64
	Severity string
}

// Rate scores a vector. For version 3.1 that is the base score, which does not
// change over time or from place to place.
func Rate(vector string) (Rating, error) {
	const bad = fail.Invalid("This is not a CVSS 3.1 or 4.0 vector. One looks like CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:N/I:N/A:H.")
	var r Rating
	vector = strings.TrimSpace(vector)
	switch {
	case len(vector) > maxVector:
		return r, bad
	case strings.HasPrefix(vector, cvss3):
		v, err := cvss31.ParseVector(vector)
		if err != nil {
			return r, bad
		}
		r.Vector, r.Score = v.Vector(), v.BaseScore()
	case strings.HasPrefix(vector, cvss4):
		v, err := cvss40.ParseVector(vector)
		if err != nil {
			return r, bad
		}
		r.Vector, r.Score = v.Vector(), v.Score()
	default:
		return r, bad
	}
	r.Score = math.Round(r.Score*10) / 10
	switch {
	case r.Score >= 9:
		r.Severity = "critical"
	case r.Score >= 7:
		r.Severity = "high"
	case r.Score >= 4:
		r.Severity = "moderate" // CVSS says medium
	case r.Score > 0:
		r.Severity = "low"
	default:
		return r, fail.Invalid("This scores 0: nothing can be read, changed or taken down. Then it is not a security problem.")
	}
	return r, nil
}
