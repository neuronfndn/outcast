package advisory

import (
	"strings"
	"time"
)

// The Open Source Vulnerability format, https://ossf.github.io/osv-schema/,
// so that scanners can read published advisories.

const osvVersion = "1.9.3"

type osv struct {
	SchemaVersion string         `json:"schema_version"`
	ID            string         `json:"id"`
	Modified      string         `json:"modified"`
	Published     string         `json:"published"`
	Withdrawn     string         `json:"withdrawn,omitempty"`
	Aliases       []string       `json:"aliases,omitempty"`
	Summary       string         `json:"summary"`
	Details       string         `json:"details"`
	Severity      []osvSeverity  `json:"severity,omitempty"`
	Affected      []osvAffected  `json:"affected,omitempty"`
	References    []osvReference `json:"references"`
	Credits       []osvCredit    `json:"credits,omitempty"`
	Specific      osvSpecific    `json:"database_specific"`
}

type osvSeverity struct {
	Type  string `json:"type"`
	Score string `json:"score"` // a vector, despite the name
}

type osvAffected struct {
	Package  *osvPackage `json:"package,omitempty"`
	Ranges   []osvRange  `json:"ranges,omitempty"`
	Versions []string    `json:"versions,omitempty"`
}

type osvPackage struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
}

type osvRange struct {
	Type   string              `json:"type"`
	Repo   string              `json:"repo,omitempty"`
	Events []map[string]string `json:"events"`
}

type osvReference struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

type osvCredit struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// osvSpecific holds what the format has no field for: a severity in words, and
// things that are not packages.
type osvSpecific struct {
	Severity string    `json:"severity"`
	Affected []Product `json:"affected,omitempty"`
}

func stamp(unix *int64) string {
	if unix == nil {
		return ""
	}
	return time.Unix(*unix, 0).UTC().Format(time.RFC3339)
}

// OSV returns what to encode for a published advisory, or nil. The addresses
// are those of the repo page and for cloning.
func (v *View) OSV(page, clone string) any {
	if !public(&v.Advisory) {
		return nil
	}
	o := &osv{SchemaVersion: osvVersion, ID: v.ID, Modified: stamp(&v.UpdatedAt), Published: stamp(v.PublishedAt), Withdrawn: stamp(v.WithdrawnAt), Summary: v.Title, Details: v.Details,
		References: []osvReference{{"ADVISORY", page + "/security/" + v.ID}, {"PACKAGE", page}},
		Specific:   osvSpecific{Severity: v.Severity}}
	if v.Cve != "" {
		o.Aliases = []string{v.Cve}
	}
	if strings.HasPrefix(v.Cvss, cvss4) {
		o.Severity = []osvSeverity{{"CVSS_V4", v.Cvss}}
	} else if v.Cvss != "" {
		o.Severity = []osvSeverity{{"CVSS_V3", v.Cvss}}
	}
	for _, p := range Products(v.Advisory) {
		if a := p.osv(); a != nil {
			o.Affected = append(o.Affected, *a)
		} else {
			o.Specific.Affected = append(o.Specific.Affected, p)
		}
	}
	// Without a commit, nobody said which ones are affected.
	if v.IntroducedCommit != "" || v.FixedCommit != "" {
		from := v.IntroducedCommit
		if from == "" {
			from = "0"
		}
		r := osvRange{Type: "GIT", Repo: clone, Events: []map[string]string{{"introduced": from}}}
		if v.FixedCommit != "" {
			r.Events = append(r.Events, map[string]string{"fixed": v.FixedCommit})
		}
		o.Affected = append(o.Affected, osvAffected{Ranges: []osvRange{r}})
	}
	if v.Credit == 1 {
		if p, ok := v.People[v.ReporterID]; ok {
			o.Credits = []osvCredit{{p.Name, "REPORTER"}}
		}
	}
	return o
}
