package home

import (
	"embed"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Each release brings the notes about itself, so a Cast never asks another
// server for news. A file is named after its day and starts with "# Title".
//
//go:embed notes/*.md
var notes embed.FS

var news = readNews()

func readNews() []Entry {
	files, err := notes.ReadDir("notes")
	if err != nil {
		panic(err)
	}
	var out []Entry
	for _, f := range files {
		b, err := notes.ReadFile("notes/" + f.Name())
		if err != nil {
			panic(err)
		}
		e, err := parseNote(f.Name(), string(b))
		if err != nil {
			panic(err) // a test reads them all, so this never ships
		}
		out = append(out, e)
	}
	slices.Reverse(out)
	return out
}

func parseNote(name, text string) (Entry, error) {
	if len(name) < len(time.DateOnly) {
		return Entry{}, fmt.Errorf("note %s: no date in the name", name)
	}
	at, err := time.Parse(time.DateOnly, name[:len(time.DateOnly)])
	if err != nil {
		return Entry{}, fmt.Errorf("note %s: %w", name, err)
	}
	title, body, _ := strings.Cut(text, "\n")
	title, ok := strings.CutPrefix(title, "# ")
	if body = strings.TrimSpace(body); !ok || body == "" {
		return Entry{}, fmt.Errorf("note %s: no title or text", name)
	}
	return Entry{Kind: "news", ID: strings.TrimSuffix(name, ".md"), At: at.Unix(), Title: title, Body: body}, nil
}
