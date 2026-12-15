package config

const (
	DefaultRefreshInterval = "12h"
	StartupAllowAll        = "allowAll"
	StartupDenyAll         = "denyAll"
)

// Config holds the plugin configuration.
type Config struct {
	StartupMode         string              `json:"startupMode,omitempty"`
	TrustedProxies      []string            `json:"trustedProxies,omitempty"`
	TrustIP             map[string][]string `json:"trustip"`
	AutoRefresh         bool                `json:"autoRefresh,omitempty"`     // enable periodic refresh
	RefreshInterval     string              `json:"refreshInterval,omitempty"` // e.g. "12h", "1h"
	DirectDepth         int                 `json:"directDepth"`               // number of hops to consider direct
	GeoLite2S3          bool                `json:"geoLite2S3,omitempty"`
	GeoLite2Enabled     bool                `json:"geoLite2Enabled,omitempty"`
	GeoLite2DownloadURL string              `json:"geoLite2DownloadURL,omitempty"` // optional MaxMind-compatible download endpoint
	Debug               bool                `json:"debug,omitempty"`
}

// CreateConfig creates the default plugin configuration.
func CreateConfig() *Config {
	return &Config{
		StartupMode:     StartupAllowAll,
		TrustIP:         make(map[string][]string),
		AutoRefresh:     true,
		RefreshInterval: DefaultRefreshInterval,
	}
}
