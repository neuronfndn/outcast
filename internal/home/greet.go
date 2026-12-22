package home

import (
	"hash/fnv"
	"strconv"
	"strings"
	"time"
)

// Greeting says hello. offset is how many minutes the visitor's clock is ahead
// of UTC, as their browser tells it; without that, the greeting fits any time.
// It stays the same for a few hours, then another one may come.
func Greeting(name, offset string, waiting int, now time.Time) string {
	ahead, err := strconv.Atoi(offset)
	if err != nil || ahead < -12*60 || ahead > 14*60 {
		return "Hello, " + name
	}
	t := now.UTC().Add(time.Duration(ahead) * time.Minute)
	part, lines := "", []string(nil)
	switch h := t.Hour(); {
	case h < 5:
		part, lines = "night", []string{"Still up, NAME?", "Night shift, NAME?", "It is very late, NAME", "The servers are awake too, NAME"}
	case h < 12:
		part, lines = "morning", []string{"Good morning, NAME", "Morning, NAME", "Coffee first, NAME?", "Fresh day, fresh diffs, NAME"}
	case h < 17:
		part, lines = "afternoon", []string{"Good afternoon, NAME", "Afternoon, NAME", "Back at it, NAME?", "What are we shipping, NAME?"}
	case h < 22:
		part, lines = "evening", []string{"Good evening, NAME", "Evening, NAME", "One more commit, NAME?", "Winding down, NAME?"}
	default:
		part, lines = "late", []string{"Getting late, NAME", "Last push of the day, NAME?", "Burning the midnight oil, NAME?"}
	}
	switch day := t.Weekday(); {
	case part == "night" || part == "late":
		if waiting == 0 {
			lines = append(lines, "Nothing is waiting, NAME. Go to bed?")
		}
	case waiting == 0:
		lines = append(lines, "Nothing waiting on you, NAME. Go outside?", "All clear, NAME")
	case day == time.Friday && part == "afternoon":
		lines = append(lines, "Friday afternoon, NAME. Merge on Monday?")
	case day == time.Monday && part == "morning":
		lines = append(lines, "Happy Monday, NAME. It gets better")
	case day == time.Saturday || day == time.Sunday:
		lines = append(lines, "Weekend mode, NAME?", "Happy "+day.String()+", NAME")
	}
	h := fnv.New32a()
	h.Write([]byte(name + t.Format(time.DateOnly) + part))
	return strings.ReplaceAll(lines[h.Sum32()%uint32(len(lines))], "NAME", name)
}
