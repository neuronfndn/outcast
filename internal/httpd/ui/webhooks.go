package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/pull"
	"github.com/neuronfndn/outcast/internal/repo"
	"github.com/neuronfndn/outcast/internal/webhook"
)

func groupName(g string) string {
	switch g {
	case webhook.Pushes:
		return "Pushes"
	case webhook.Pulls:
		return "Push requests"
	case webhook.Reviews:
		return "Reviews"
	case webhook.Comments:
		return "Comments"
	case webhook.Releases:
		return "Releases"
	}
	return "Check results"
}

func eventNames(h webhook.Hook) string {
	var out []string
	for _, g := range h.Events {
		out = append(out, groupName(g))
	}
	return strings.Join(out, ", ")
}

func pauseAction(h webhook.Hook) string {
	if h.PausedAt != nil {
		return "/resume"
	}
	return "/pause"
}

func deliveryWord(d dbq.DeliveriesRow) string {
	switch {
	case d.NextAt != nil:
		return "Waiting"
	case d.Note != "":
		return "Failed"
	}
	return "Arrived"
}

func deliveryIcon(d dbq.DeliveriesRow) string {
	return map[string]string{"Waiting": "clock", "Failed": "close", "Arrived": "check"}[deliveryWord(d)]
}

func deliveryClass(d dbq.DeliveriesRow) string {
	return map[string]string{"Waiting": "checks-running", "Failed": "checks-failed", "Arrived": "checks-passed"}[deliveryWord(d)]
}

func pretty(body string) string {
	var b bytes.Buffer
	if json.Indent(&b, []byte(body), "", "  ") != nil {
		return body
	}
	return b.String()
}

// checkBox turns the state of checks into that of a line in a status box.
func checkBox(state string) string {
	switch state {
	case pull.CheckPassed:
		return "ok"
	case pull.CheckFailed:
		return "bad"
	}
	return "wait"
}

func checksText(state string) string {
	switch state {
	case pull.CheckPassed:
		return "Checks passed"
	case pull.CheckFailed:
		return "A check failed"
	}
	return "Checks are running"
}

func checksTitle(list []pull.Check) string {
	n := map[string]int{}
	for _, c := range list {
		n[c.State]++
	}
	switch all := len(list); {
	case n[pull.CheckPassed] == all && all == 1:
		return "The check passed"
	case n[pull.CheckPassed] == all:
		return fmt.Sprintf("All %d checks passed", all)
	case n[pull.CheckFailed] > 0:
		return fmt.Sprintf("%d of %s failed", n[pull.CheckFailed], plural(all, "check"))
	default:
		return fmt.Sprintf("%d of %s passed so far", n[pull.CheckPassed], plural(all, "check"))
	}
}

func checkNote(c pull.Check) string {
	if c.State == pull.CheckMissing {
		return "Waiting for a report"
	}
	note := c.Summary
	if note == "" {
		note = strings.ToUpper(c.State[:1]) + c.State[1:]
	}
	if c.By != "" {
		note += " · from " + c.By
	}
	return note
}

func ruleText(x dbq.ReviewRule) string {
	var parts []string
	if x.Approvals > 0 {
		parts = append(parts, plural(int(x.Approvals), "approval"))
	}
	if names := repo.CheckNames(x); len(names) > 0 {
		parts = append(parts, "checks: "+strings.Join(names, ", "))
	}
	return strings.Join(parts, " · ")
}
