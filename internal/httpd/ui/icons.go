package ui

import "github.com/a-h/templ"

// Outline icons on a 24 by 24 grid, drawn for Outcast.
var icons = map[string]string{
	"code":     `<path d="m8 7-5 5 5 5M16 7l5 5-5 5"/>`,
	"branch":   `<circle cx="7" cy="5" r="2"/><circle cx="7" cy="19" r="2"/><circle cx="17" cy="7" r="2"/><path d="M7 7v10M17 9c0 4-3 5-6 5-2 0-4 .5-4 3"/>`,
	"push":     `<circle cx="6" cy="18" r="2"/><circle cx="18" cy="18" r="2"/><path d="M6 16V6M3 9l3-3 3 3M18 16v-5a4 4 0 0 0-4-4h-2"/>`,
	"stack":    `<path d="m12 3 9 5-9 5-9-5zM3 12l9 5 9-5M3 16l9 5 9-5"/>`,
	"settings": `<path d="M4 7h9M19 7h1M4 17h1M11 17h9"/><circle cx="16" cy="7" r="3"/><circle cx="8" cy="17" r="3"/>`,
	"commits":  `<path d="M4 5v4h4M4.5 9A8.500 8.500 0 1 1 4 14M12 8v4l3 2"/>`,
	"folder":   `<path d="M3 7a2 2 0 0 1 2-2h4l3 3h7a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`,
	"file":     `<path d="M14 3v5h5M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z"/>`,
	"book":     `<path d="M12 6c-2-1.500-5-2-8-1.500V18c3-.500 6 0 8 1.500 2-1.500 5-2 8-1.500V4.500C17 4 14 4.500 12 6zm0 0v13.500"/>`,
	"link":     `<path d="M10 14a4 4 0 0 0 6 0l4-4a4 4 0 0 0-6-6l-1 1M14 10a4 4 0 0 0-6 0l-4 4a4 4 0 0 0 6 6l1-1"/>`,
	"chevron":  `<path d="m9 6 6 6-6 6"/>`,
	"updown":   `<path d="m8 9 4-4 4 4M8 15l4 4 4-4"/>`,
	"down":     `<path d="m6 9 6 6 6-6"/>`,
	"lock":     `<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`,
	"person":   `<circle cx="12" cy="8" r="4"/><path d="M5 20c0-4 3-6 7-6s7 2 7 6"/>`,
	"copy":     `<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>`,
}

func icon(name string) templ.Component {
	return templ.Raw(`<svg class="icon" viewBox="0 0 24 24" aria-hidden="true">` + icons[name] + `</svg>`)
}
