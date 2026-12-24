package profile

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/neuronfndn/outcast/internal/db/dbq"
	"github.com/neuronfndn/outcast/internal/fail"
)

// Link is how a link is shown. Site names a logo; it is empty for sites that
// are not known, whose Label is their address.
type Link struct{ URL, Label, Site string }

// sites lists where a person's page is on well-known sites. The host must
// match exactly, so a lookalike address never gets a logo.
var sites = map[string]struct{ name, prefix string }{
	"github.com": {"github", ""}, "gitlab.com": {"gitlab", ""}, "codeberg.org": {"codeberg", ""},
	"tangled.org": {"tangled", ""}, "tangled.sh": {"tangled", ""},
	"x.com": {"x", ""}, "twitter.com": {"x", ""}, "bsky.app": {"bluesky", "profile/"},
	"youtube.com": {"youtube", "@"}, "twitch.tv": {"twitch", ""}, "reddit.com": {"reddit", "user/"},
}

// mastodons are large servers whose names do not say what they run.
var mastodons = map[string]bool{
	"mstdn.social": true, "mas.to": true, "fosstodon.org": true, "hachyderm.io": true, "infosec.exchange": true, "tech.lgbt": true,
	"social.lol": true, "techhub.social": true, "floss.social": true, "chaos.social": true, "indieweb.social": true, "mathstodon.xyz": true,
}

var handleRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9_-])?$|^_[A-Za-z0-9_]{1,98}$`)

func Links(u dbq.User) []Link {
	var out []Link
	for l := range strings.SplitSeq(u.Links, "\n") {
		if l != "" {
			out = append(out, Describe(l))
		}
	}
	return out
}

// ShownLinks leaves out the one that the connected account already is.
func (p *Profile) ShownLinks() []Link {
	return slices.DeleteFunc(Links(p.User), func(l Link) bool {
		return p.Connected != nil && l.Site == "bluesky" && strings.EqualFold(l.Label, p.Connected.Handle)
	})
}

// Describe recognizes the page of a person on a known site and shows their
// name there. Of other links it shows the address without the noise.
func Describe(link string) Link {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" {
		return Link{URL: link, Label: link}
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	page := strings.Trim(u.EscapedPath(), "/")
	if s, ok := sites[host]; ok {
		if name, ok := strings.CutPrefix(page, s.prefix); ok {
			if name = strings.TrimPrefix(name, "@"); handleRE.MatchString(name) {
				return Link{link, name, s.name}
			}
		}
	}
	if mastodons[host] || strings.HasPrefix(host, "mastodon.") {
		if name, ok := strings.CutPrefix(page, "@"); ok && handleRE.MatchString(name) {
			return Link{link, "@" + name + "@" + host, "mastodon"}
		}
	}
	return Link{URL: link, Label: strings.TrimSuffix(host+"/"+page, "/")}
}

func cleanLink(l string) (string, error) {
	if l = strings.TrimSpace(l); !strings.Contains(l, "://") {
		l = "https://" + l
	}
	u, err := url.Parse(l)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || !strings.Contains(u.Hostname(), ".") || u.User != nil ||
		strings.ContainsFunc(u.Host, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", fail.Invalid("Links must be web addresses, such as https://example.com.")
	}
	if l = u.String(); len(l) > maxLink {
		return "", fail.Invalidf("A link can be up to %d characters.", maxLink)
	}
	return l, nil
}

// cleanLinks checks links and joins them for storage. Empty ones are skipped.
func cleanLinks(list []string) (string, error) {
	var out []string
	for _, l := range list {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		l, err := cleanLink(l)
		if err != nil {
			return "", err
		}
		out = append(out, l)
	}
	if len(out) > MaxLinks {
		return "", fail.Invalidf("You can add up to %d links.", MaxLinks)
	}
	return strings.Join(out, "\n"), nil
}
