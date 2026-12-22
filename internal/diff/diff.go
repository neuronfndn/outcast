// Package diff reads the patches that git prints.
package diff

import (
	"strconv"
	"strings"
)

type Hunk struct{ OldStart, OldLines, NewStart, NewLines int }

type File struct {
	Old, New       string // paths; equal unless renamed
	Status         string // modified, added, deleted or renamed
	Binary         bool
	Hunks          []Hunk
	Added, Removed int
	Patch          string // this file's part of the patch, always valid UTF-8
}

// Parse splits a patch made with a/ and b/ prefixes into files.
func Parse(patch []byte) []File {
	var files []File
	s := string(patch)
	for s != "" {
		if !strings.HasPrefix(s, "diff --git ") {
			break
		}
		end := len(s)
		// Lines of content start with a space, +, - or \, so this is a header.
		if i := strings.Index(s, "\ndiff --git "); i >= 0 {
			end = i + 1
		}
		files = append(files, parseFile(s[:end]))
		s = s[end:]
	}
	return files
}

func parseFile(p string) File {
	f := File{Status: "modified", Patch: strings.ToValidUTF8(p, "\uFFFD")}
	oldLeft, newLeft := 0, 0
	for line := range strings.SplitSeq(strings.TrimSuffix(p, "\n"), "\n") {
		if oldLeft > 0 || newLeft > 0 {
			switch {
			case strings.HasPrefix(line, "+"):
				newLeft--
				f.Added++
			case strings.HasPrefix(line, "-"):
				oldLeft--
				f.Removed++
			case strings.HasPrefix(line, "\\"):
			default:
				oldLeft--
				newLeft--
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			f.Old, f.New = sameNames(strings.TrimPrefix(line, "diff --git "))
		case strings.HasPrefix(line, "new file mode"):
			f.Status = "added"
		case strings.HasPrefix(line, "deleted file mode"):
			f.Status = "deleted"
		case strings.HasPrefix(line, "rename from "):
			f.Status, f.Old = "renamed", unquote(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			f.New = unquote(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "--- ") && len(f.Hunks) == 0:
			if n := name(line[4:], "a/"); n != "" {
				f.Old = n
				if f.Status == "deleted" {
					f.New = n
				}
			}
		case strings.HasPrefix(line, "+++ ") && len(f.Hunks) == 0:
			if n := name(line[4:], "b/"); n != "" {
				f.New = n
				if f.Status == "added" {
					f.Old = n
				}
			}
		case strings.HasPrefix(line, "Binary files "):
			f.Binary = true
		case strings.HasPrefix(line, "@@ "):
			h, ok := parseHunk(line)
			if ok {
				f.Hunks = append(f.Hunks, h)
				oldLeft, newLeft = h.OldLines, h.NewLines
			}
		}
	}
	f.Old, f.New = strings.ToValidUTF8(f.Old, "\uFFFD"), strings.ToValidUTF8(f.New, "\uFFFD")
	return f
}

func parseHunk(line string) (h Hunk, ok bool) {
	parts := strings.SplitN(line, " ", 4)
	if len(parts) < 4 || !strings.HasPrefix(parts[1], "-") || !strings.HasPrefix(parts[2], "+") {
		return h, false
	}
	num := func(s string) (start, n int, ok bool) {
		a, b, has := strings.Cut(s[1:], ",")
		start, err := strconv.Atoi(a)
		n = 1
		if has && err == nil {
			n, err = strconv.Atoi(b)
		}
		return start, n, err == nil
	}
	var ok1, ok2 bool
	h.OldStart, h.OldLines, ok1 = num(parts[1])
	h.NewStart, h.NewLines, ok2 = num(parts[2])
	return h, ok1 && ok2
}

func name(s, prefix string) string {
	s = strings.TrimSuffix(s, "\t") // git adds one after names with spaces
	if s == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(unquote(s), prefix)
}

// sameNames reads "a/x b/x", the only form without other headers that name the
// file, where both names are the same.
func sameNames(s string) (string, string) {
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s, `" "`); i > 0 {
			return strings.TrimPrefix(unquote(s[:i+1]), "a/"), strings.TrimPrefix(unquote(s[i+2:]), "b/")
		}
	}
	if n := len(s); n >= 5 && n%2 == 1 {
		return strings.TrimPrefix(s[:n/2], "a/"), strings.TrimPrefix(s[n/2+1:], "b/")
	}
	return s, s
}

// unquote undoes git's C-style quoting.
func unquote(s string) string {
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	s = s[1 : len(s)-1]
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if j := strings.IndexByte("abtnvfr", s[i]); j >= 0 {
			b.WriteByte("\a\b\t\n\v\f\r"[j])
		} else if s[i] >= '0' && s[i] <= '3' && i+2 < len(s) {
			n, _ := strconv.ParseUint(s[i:i+3], 8, 8)
			b.WriteByte(byte(n))
			i += 2
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// Follow finds where lines from..to of a file are after a change, given the
// files of a patch. It is false if any of the lines was touched or removed, or
// something was inserted between them.
func Follow(files []File, path string, from, to int) (newPath string, newFrom, newTo int, ok bool) {
	for _, f := range files {
		if f.Status == "added" || f.Old != path {
			continue
		}
		if f.Status == "deleted" || f.Binary {
			return "", 0, 0, false
		}
		shift := 0
		for _, h := range f.Hunks {
			if h.OldLines == 0 { // inserted after line OldStart
				if h.OldStart >= to {
					break
				}
				if h.OldStart >= from {
					return "", 0, 0, false
				}
			} else {
				if h.OldStart > to {
					break
				}
				if h.OldStart+h.OldLines > from {
					return "", 0, 0, false
				}
			}
			shift += h.NewLines - h.OldLines
		}
		return f.New, from + shift, to + shift, true
	}
	return path, from, to, true
}

// Shows reports whether a line is part of the patch, on the old or new side.
func (f File) Shows(old bool, line int) bool {
	for _, h := range f.Hunks {
		start, n := h.NewStart, h.NewLines
		if old {
			start, n = h.OldStart, h.OldLines
		}
		if line >= start && line < start+n {
			return true
		}
	}
	return false
}
