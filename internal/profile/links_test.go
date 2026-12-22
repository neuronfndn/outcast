package profile

import "testing"

func TestDescribe(t *testing.T) {
	for in, want := range map[string]Link{
		"https://github.com/amy":                  {Label: "amy", Site: "github"},
		"https://www.GitHub.com/amy/?tab=repos":   {Label: "amy", Site: "github"},
		"https://twitter.com/_amy":                {Label: "_amy", Site: "x"},
		"https://x.com/amy":                       {Label: "amy", Site: "x"},
		"https://bsky.app/profile/amy.dev":        {Label: "amy.dev", Site: "bluesky"},
		"https://hachyderm.io/@amy":               {Label: "@amy@hachyderm.io", Site: "mastodon"},
		"https://mastodon.social/@amy":            {Label: "@amy@mastodon.social", Site: "mastodon"},
		"https://youtube.com/@amy":                {Label: "amy", Site: "youtube"},
		"https://tangled.org/@amy.dev":            {Label: "amy.dev", Site: "tangled"},
		"https://github.com/amy/kelp":             {Label: "github.com/amy/kelp"},
		"https://github.com":                      {Label: "github.com"},
		"https://bsky.app/amy":                    {Label: "bsky.app/amy"},
		"https://medium.com/@amy":                 {Label: "medium.com/@amy"},
		"https://github.com.evil.example/amy":     {Label: "github.com.evil.example/amy"},
		"https://github.com:8443/amy":             {Label: "github.com:8443/amy"},
		"https://www.example.com/blog/a/?utm=1#x": {Label: "example.com/blog/a"},
		"https://example.com/%E2%80%AEtxt":        {Label: "example.com/%E2%80%AEtxt"},
	} {
		want.URL = in
		if got := Describe(in); got != want {
			t.Errorf("%s: got %+v", in, got)
		}
	}
}
