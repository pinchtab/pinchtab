package bridge

import (
	"context"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// ClearCookies clears all browser cookies.
// This affects all origins and does not require an active tab.
func (b *Bridge) ClearCookies(ctx context.Context) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return chromedp.FromContext(ctx).Target.Execute(ctx, "Network.clearBrowserCookies", nil, nil)
	}))
}

func (b *Bridge) DeleteCookie(ctx context.Context, name, url, domain, path string) error {
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		if url == "" && domain == "" {
			if err := chromedp.Location(&url).Do(ctx); err != nil {
				return err
			}
		}
		params := network.DeleteCookies(name)
		if url != "" {
			params = params.WithURL(url)
		}
		if domain != "" {
			params = params.WithDomain(domain)
		}
		if path != "" {
			params = params.WithPath(path)
		}
		return params.Do(ctx)
	}))
}
