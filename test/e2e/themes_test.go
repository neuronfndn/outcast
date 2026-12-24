package e2e

import "testing"

// A theme is only for the one who chose it, and only one that exists.
func TestThemes(t *testing.T) {
	c := startCast(t, nil)
	root := c.admin()
	amy := root.invite("amy")
	lacks(t, "the default", amy.get("/").want(t, 200), "theme-", "themes.css")
	amy.post("/-/settings/theme", "theme", "mono").want(t, 200, `class="theme-mono"`, "themes.css")
	amy.get("/").want(t, 200, `class="theme-mono"`)
	lacks(t, "the page of others", root.get("/amy").want(t, 200), "theme-mono", "themes.css")
	lacks(t, "the page of visitors", c.browser().get("/amy"), "theme-mono")
	amy.post("/-/settings/theme", "theme", `x" onload="alert(1)`).want(t, 422, "no such theme")
	amy.post("/-/settings/theme", "theme", "flat").want(t, 200, `class="theme-flat"`)
	lacks(t, "the default again", amy.post("/-/settings/theme", "theme", "").want(t, 200), `class="theme-`, "themes.css")
}
