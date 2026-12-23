package ui

import (
	"context"

	"github.com/neuronfndn/outcast/internal/settings"
)

// siteInfo is what any part of a page may need to know about the Cast and the
// viewer, without every template passing it on.
type siteInfo struct {
	Page
	settings.Values
}

type siteKey struct{}

func WithSite(ctx context.Context, p Page, v settings.Values) context.Context {
	return context.WithValue(ctx, siteKey{}, siteInfo{p, v})
}

func site(ctx context.Context) siteInfo {
	if s, ok := ctx.Value(siteKey{}).(siteInfo); ok {
		return s
	}
	return siteInfo{Values: settings.Defaults()}
}

func accentClass(ctx context.Context) string {
	if a := site(ctx).Accent; a != "" {
		return "accent-" + a
	}
	return ""
}
