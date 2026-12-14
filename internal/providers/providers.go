package providers

type Provider string

const (
	Unknown    Provider = "unknown"
	Direct     Provider = "direct"
	Cloudfront Provider = "cloudfront"
	Cloudflare Provider = "cloudflare"
)
