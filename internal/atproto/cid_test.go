package atproto

import (
	"encoding/json"
	"strings"
	"testing"
)

// The record and its CID are real ones, of a public comment on Tangled.
func TestCID(t *testing.T) {
	const record = `{"$type":"org.tangled.feed.comment","body":{"$type":"org.tangled.markup.markdown","text":"and LGTM, if I do say so myself."},"createdAt":"2026-12-21T22:31:09Z","subject":{"$type":"com.atproto.repo.strongRef","cid":"bafyreibcl2cofgwoi3arb4hin3vgdrexvbnviw6nwjmyjskfhl3zm4wxiq","uri":"at://did:plc:j5hmlfdrwkvtxm7cjmu7j2is/org.tangled.track.ticket/5006"},"x-tngl-editor":"did:plc:3fwecdnvtcscjnrx2p4n7alz"}`
	d := json.NewDecoder(strings.NewReader(record))
	d.UseNumber()
	var v map[string]any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	const want = "bafyreigunz65cvju5efuygdsm7fv4wk6mx5yye2zxs35q56da6luq4dgam"
	if got, err := CID(v); got != want || err != nil {
		t.Errorf("%s, %v", got, err)
	}
	v["body"].(map[string]any)["text"] = "and LGTM"
	if got, _ := CID(v); got == want {
		t.Error("another text has the same CID")
	}
	for _, bad := range []any{json.Number("1.5"), "\xff", map[string]any{"$link": "zzz"}, 3} {
		if _, err := CID(bad); err == nil {
			t.Errorf("%v has a CID", bad)
		}
	}
}
