package ui

import (
	"strings"

	"github.com/a-h/templ"
)

// Outline icons on a 24 by 24 grid, drawn for Outcast.
var icons = map[string]string{
	"code":     `<path d="m8 7-5 5 5 5M16 7l5 5-5 5"/>`,
	"branch":   `<circle cx="7" cy="5" r="2"/><circle cx="7" cy="19" r="2"/><circle cx="17" cy="7" r="2"/><path d="M7 7v10M17 9c0 4-3 5-6 5-2 0-4 .5-4 3"/>`,
	"fork":     `<circle cx="6" cy="5" r="2"/><circle cx="18" cy="5" r="2"/><circle cx="12" cy="19" r="2"/><path d="M6 7v1a4 4 0 0 0 4 4h4a4 4 0 0 0 4-4V7M12 12v5"/>`,
	"check":    `<path d="m5 12 5 5 9-10"/>`,
	"push":     `<circle cx="6" cy="18" r="2"/><circle cx="18" cy="18" r="2"/><path d="M6 16V6M3 9l3-3 3 3M18 16v-5a4 4 0 0 0-4-4h-2"/>`,
	"merge":    `<circle cx="7" cy="5" r="2"/><circle cx="7" cy="19" r="2"/><circle cx="17" cy="12" r="2"/><path d="M7 7v10M7 7c0 3 3 5 8 5"/>`,
	"comment":  `<path d="M5 5h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-7l-5 4v-4H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z"/>`,
	"clock":    `<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>`,
	"stack":    `<path d="m12 3 9 5-9 5-9-5zM3 12l9 5 9-5M3 16l9 5 9-5"/>`,
	"settings": `<path d="M4 7h9M19 7h1M4 17h1M11 17h9"/><circle cx="16" cy="7" r="3"/><circle cx="8" cy="17" r="3"/>`,
	"commits":  `<path d="M4 5v4h4M4.5 9A8.500 8.500 0 1 1 4 14M12 8v4l3 2"/>`,
	"folder":   `<path d="M3 7a2 2 0 0 1 2-2h4l3 3h7a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`,
	"file":     `<path d="M14 3v5h5M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z"/>`,
	"book":     `<path d="M12 6c-2-1.500-5-2-8-1.500V18c3-.500 6 0 8 1.500 2-1.500 5-2 8-1.500V4.500C17 4 14 4.500 12 6zm0 0v13.500"/>`,
	"link":     `<path d="M10 14a4 4 0 0 0 6 0l4-4a4 4 0 0 0-6-6l-1 1M14 10a4 4 0 0 0-6 0l-4 4a4 4 0 0 0 6 6l1-1"/>`,
	"chevron":  `<path d="m9 6 6 6-6 6"/>`,
	"org":      `<path d="M4 21V5a2 2 0 0 1 2-2h7a2 2 0 0 1 2 2v16M15 10h3a2 2 0 0 1 2 2v9M2 21h20M8 8h3M8 12h3M8 16h3"/>`,
	"updown":   `<path d="m8 9 4-4 4 4M8 15l4 4 4-4"/>`,
	"down":     `<path d="m6 9 6 6 6-6"/>`,
	"pod":      `<path d="M12 3c3 2 5 5 5 9v5H7v-5c0-4 2-7 5-9zM7 13l-3 3v3l3-2M17 13l3 3v3l-3-2M10 20.500h4"/><circle cx="12" cy="10.500" r="1.500"/>`,
	"lock":     `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`,
	"person":   `<circle cx="12" cy="8" r="4"/><path d="M5 20c0-4 3-6 7-6s7 2 7 6"/>`,
	"bot":      `<rect x="4" y="8" width="16" height="12" rx="3"/><path d="M12 8V4M9 13v2M15 13v2M2 13v3M22 13v3"/>`,
	"globe":    `<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 2.500 4 5.500 4 9s-1 6.500-4 9c-3-2.500-4-5.500-4-9s1-6.500 4-9z"/>`,
	"trash":    `<path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2M6 7l1 12a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1l1-12M10 11v5M14 11v5"/>`,
	"key":      `<circle cx="8" cy="15" r="4"/><path d="m11 12 8-8M16 7l3 3"/>`,
	"lifebuoy": `<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="4"/><path d="m9 9-3.500-3.500M15 9l3.500-3.500M15 15l3.500 3.500M9 15l-3.500 3.500"/>`,
	"terminal": `<rect x="3" y="4" width="18" height="16" rx="3"/><path d="m7 9 3 3-3 3M13 15h4"/>`,
	"laptop":   `<rect x="5" y="5" width="14" height="10" rx="2"/><path d="M3 19h18"/>`,
	"ticket":   `<path d="M4 6h16v4a2 2 0 0 0 0 4v4H4v-4a2 2 0 0 0 0-4zM14 6v2M14 11v2M14 16v2"/>`,
	"mail":     `<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m4 7 8 6 8-6"/>`,
	"door":     `<path d="M14 4H7a1 1 0 0 0-1 1v14a1 1 0 0 0 1 1h7M11 12h10M18 9l3 3-3 3"/>`,
	"download": `<path d="M12 4v11M7.500 10.500 12 15l4.500-4.500M5 20h14"/>`,
	"picture":  `<rect x="3" y="4" width="18" height="16" rx="3"/><circle cx="8.500" cy="9.500" r="1.500"/><path d="m4 18 5.500-5 3.500 3 3-2.500 4.500 4"/>`,
	"overview": `<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M3 10h18M9 10v10"/>`,
	"repo":     `<path d="M7 3h11a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM5 18a2 2 0 0 1 2-2h12M10 3v6l2-1.500L14 9V3"/>`,
	"commit":   `<circle cx="12" cy="12" r="3.500"/><path d="M2 12h6.500M15.500 12H22"/>`,
	"earlier":  `<path d="M19 12H5M11 6l-6 6 6 6"/>`,
	"tag":      `<path d="M4 4h7l9 9-7 7-9-9z"/><circle cx="8.500" cy="8.500" r="1"/>`,
	"bell":     `<path d="M6 16V11a6 6 0 0 1 12 0v5l2 2H4zM10 21h4"/>`,
	"mute":     `<path d="M8 6a6 6 0 0 1 10 5v4M6 10v6l-2 2h13M10 21h4M4 4l16 16"/>`,
	"search":   `<circle cx="11" cy="11" r="7"/><path d="m16 16 5 5"/>`,
	"later":    `<path d="M5 12h14M13 6l6 6-6 6"/>`,
	"close":    `<path d="m6 6 12 12M18 6 6 18"/>`,
	"plus":     `<path d="M12 5v14M5 12h14"/>`,
	"shield":   `<path d="M12 3l7 3v5c0 5-3 8-7 10-4-2-7-5-7-10V6z"/>`,
	"distrust": `<path d="M12 3l7 3v5c0 5-3 8-7 10-4-2-7-5-7-10V6zM9.500 9.500l5 5M14.500 9.500l-5 5"/>`,
	"pencil":   `<path d="m4 20 1-4L16 5a2 2 0 0 1 3 3L8 19z"/>`,
	"place":    `<path d="M12 21c5-5 7-8 7-11a7 7 0 0 0-14 0c0 3 2 6 7 11z"/><circle cx="12" cy="10" r="2.500"/>`,
	"calendar": `<rect x="4" y="5" width="16" height="16" rx="2"/><path d="M4 10h16M8 3v4M16 3v4"/>`,
	"people":   `<circle cx="9" cy="8" r="3.500"/><path d="M2.500 20c.5-4 3-6 6.500-6s6 2 6.500 6M15.500 4.800a3.500 3.500 0 0 1 0 6.400M18 14.500c2 .8 3.200 2.700 3.500 5.500"/>`,
	"flag":     `<path d="M6 21V4M6 5c4-2.500 7 2 12 0v9c-5 2-8-2.500-12 0"/>`,
	"horn":     `<path d="M4 10v4a1 1 0 0 0 1 1h3l9 4V5L8 9H5a1 1 0 0 0-1 1zM8 15l1.500 5H12l-1.200-4M20 10v4"/>`,
	"eye":      `<path d="M2.500 12C5 7.500 8 5.500 12 5.500s7 2 9.500 6.500c-2.500 4.500-5.500 6.500-9.500 6.500S5 16.500 2.500 12z"/><circle cx="12" cy="12" r="3"/>`,
	"bookmark": `<path d="M7 3h10a1 1 0 0 1 1 1v17l-6-4.500L6 21V4a1 1 0 0 1 1-1z"/>`,
	"star":     `<path d="M12 3.500l2.600 5.400 5.900.800-4.300 4.100 1.050 5.900L12 16.900l-5.250 2.800 1.050-5.900L3.500 9.700l5.900-.800z"/>`,
	"refresh":  `<path d="M20 12a8 8 0 1 1-2.500-5.800L20 8.500M20 4v4.500h-4.500"/>`,
	"pause":    `<path d="M9 5v14M15 5v14"/>`,
	"copy":     `<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>`,
}

func icon(name string) templ.Component {
	return templ.Raw(`<svg class="icon" viewBox="0 0 24 24" aria-hidden="true">` + icons[name] + `</svg>`)
}

// actionIcon is the icon beside the words of a quiet button.
func actionIcon(words string) string {
	first, _, _ := strings.Cut(words, " ")
	switch first {
	case "Remove", "Delete", "Forget":
		return "trash"
	case "Edit":
		return "pencil"
	case "Report":
		return "flag"
	case "Distrust":
		return "distrust"
	case "Replace":
		return "refresh"
	case "Leave", "Sign":
		return "door"
	case "Disable", "Suspend":
		return "lock"
	case "Ask", "Assign", "Make":
		return "person"
	case "Verify", "Unsuspend":
		return "check"
	case "Create":
		return "link"
	}
	return "close"
}
