package pricing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAWSFeedURL is the zero-IAM public JSON feed for AWS EC2 On-Demand + Spot pricing.
	DefaultAWSFeedURL = "https://ec2.shop/"
	// DefaultAzureFeedURL is Microsoft's official zero-auth Azure Retail Prices JSON API.
	DefaultAzureFeedURL = "https://prices.azure.com/api/retail/prices"
	// DefaultFeedURL is the default public pricing feed URL (AWS EC2).
	DefaultFeedURL = DefaultAWSFeedURL

	// DefaultAWSRegion is the default AWS region when none is provided.
	DefaultAWSRegion = "us-east-1"
	// DefaultAzureRegion is the default Azure ARM region when none is provided.
	DefaultAzureRegion = "eastus"
	// DefaultRegion is the default cloud region.
	DefaultRegion = DefaultAWSRegion

	// ProviderAWS identifies Amazon Web Services (EC2 / EKS).
	ProviderAWS = "aws"
	// ProviderAzure identifies Microsoft Azure (AKS).
	ProviderAzure = "azure"
	// ProviderAll refreshes pricing feeds for all built-in cloud providers.
	ProviderAll = "all"

	cacheTTL            = 24 * time.Hour
	firstRunSyncTimeout = 2 * time.Second
	refreshTimeout      = 5 * time.Second
	maxPricingFeedBytes = 8 * 1024 * 1024
)

// FeedParser parses raw JSON bytes from a cloud pricing feed into normalized
// InstancePrice entries keyed by instance type. Custom cloud providers
// (Alibaba, OCI, GCP, or internal FinOps endpoints) can supply their own
// FeedParser to RefreshWithParser.
type FeedParser func(data []byte) (map[string]InstancePrice, error)

type pricingSnapshot struct {
	Version   int                      `json:"version"`
	Region    string                   `json:"region,omitempty"`
	UpdatedAt time.Time                `json:"updatedAt"`
	Prices    map[string]InstancePrice `json:"prices"`
}

// DefaultCachePath returns the default on-disk pricing cache path
// (~/.karplens/pricing-cache.json), or an empty string if the user home
// directory cannot be determined.
func DefaultCachePath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".karplens", "pricing-cache.json")
}

// LoadWithCache loads the compile-time embedded baseline catalog immediately,
// overlays cachePath if present and matching region, and when !offline:
//   - if cachePath does not exist yet, performs a fast bounded 2-second
//     synchronous refresh (silently falling back to embedded on timeout/error);
//   - if cachePath exists and is older than 24h, starts a non-blocking
//     background refresh (5s timeout) so CLI startup remains <1ms.
func LoadWithCache(cachePath, region string, offline bool) *Catalog {
	return loadWithCache(cachePath, region, offline, DefaultAWSFeedURL, DefaultAzureFeedURL, firstRunSyncTimeout)
}

func loadWithCache(cachePath, region string, offline bool, awsURL, azureURL string, syncTimeout time.Duration) *Catalog {
	cat := NewEmbeddedCatalog()
	normRegion := RegionFromZone(region)
	provider := DetectProvider("", normRegion)

	cacheExists := false
	cacheAge := cacheTTL + time.Second
	if cachePath != "" {
		var fileModTime time.Time
		if info, err := os.Stat(cachePath); err == nil {
			cacheExists = true
			fileModTime = info.ModTime()
		}
		if data, err := os.ReadFile(cachePath); err == nil {
			var snap pricingSnapshot
			if err := json.Unmarshal(data, &snap); err == nil && len(snap.Prices) > 0 {
				regionMatches := normRegion == "" || snap.Region == "" || strings.EqualFold(snap.Region, normRegion)
				if regionMatches {
					cat.merge(snap.Prices, snap.Region, snap.UpdatedAt)
					switch {
					case !snap.UpdatedAt.IsZero():
						cacheAge = time.Since(snap.UpdatedAt)
					case !fileModTime.IsZero():
						cacheAge = time.Since(fileModTime)
					}
				}
			}
		}
	}

	if !offline && cachePath != "" {
		if !cacheExists {
			ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
			defer cancel()
			cat.refreshFromFeeds(ctx, provider, normRegion, cachePath, awsURL, azureURL)
		} else if cacheAge >= cacheTTL {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), refreshTimeout)
				defer cancel()
				cat.refreshFromFeeds(ctx, provider, normRegion, cachePath, awsURL, azureURL)
			}()
		}
	}

	return cat
}

func (c *Catalog) refreshFromFeeds(ctx context.Context, provider, region, cachePath, awsURL, azureURL string) {
	// Best-effort refresh; embedded/cached pricing remains active on error.
	switch provider {
	case ProviderAWS:
		if err := c.RefreshFromURL(ctx, awsURL, region, cachePath); err != nil {
			return
		}
	case ProviderAzure:
		if err := c.RefreshFromURL(ctx, azureURL, region, cachePath); err != nil {
			return
		}
	default:
		awsErr := c.RefreshFromURL(ctx, awsURL, DefaultAWSRegion, "")
		azureErr := c.RefreshFromURL(ctx, azureURL, DefaultAzureRegion, "")
		if awsErr == nil || azureErr == nil {
			if err := c.saveCache(cachePath, region, time.Now().UTC()); err != nil {
				return
			}
		}
	}
}

// RefreshFromURL fetches a public cloud pricing JSON feed (auto-detecting AWS
// EC2, Azure Retail Prices, or custom flat map JSON), merges the parsed entries
// into the catalog, and atomically persists cachePath (0600) if non-empty.
func (c *Catalog) RefreshFromURL(ctx context.Context, feedURL, region, cachePath string) error {
	normRegion := RegionFromZone(region)
	targetURL, resolvedRegion, err := buildFeedURL(feedURL, normRegion)
	if err != nil {
		return err
	}
	return c.RefreshWithParser(ctx, targetURL, resolvedRegion, cachePath, ParseAutoFeed)
}

// RefreshWithParser fetches feedURL with a strict HTTP client (5s timeout,
// redirects blocked, 8 MiB response cap), decodes it with parser, merges into
// the catalog, and atomically writes cachePath (0600) if non-empty.
func (c *Catalog) RefreshWithParser(ctx context.Context, feedURL, region, cachePath string, parser FeedParser) error {
	if c == nil {
		return errors.New("pricing: cannot refresh nil catalog")
	}
	if parser == nil {
		return errors.New("pricing: feed parser is required")
	}
	if err := validateFeedURL(feedURL); err != nil {
		return err
	}

	cli := &http.Client{
		Timeout: refreshTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return fmt.Errorf("build pricing request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "karplens")

	// #nosec G107 -- feedURL is validated to http/https and redirects are disabled.
	resp, err := cli.Do(req)
	if err != nil {
		return fmt.Errorf("fetch pricing feed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("pricing feed returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPricingFeedBytes+1))
	if err != nil {
		return fmt.Errorf("read pricing feed: %w", err)
	}
	if len(body) > maxPricingFeedBytes {
		return fmt.Errorf("pricing feed exceeds %d bytes", maxPricingFeedBytes)
	}

	parsed, err := parser(body)
	if err != nil {
		return err
	}
	if len(parsed) == 0 {
		return errors.New("pricing feed contained zero valid instance prices")
	}

	now := time.Now().UTC()
	c.merge(parsed, RegionFromZone(region), now)

	if cachePath != "" {
		return c.saveCache(cachePath, RegionFromZone(region), now)
	}
	return nil
}

// DetectProvider infers the cloud provider ("aws", "azure", or "all") from an
// explicit provider name or cloud region/zone string.
func DetectProvider(provider, region string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case ProviderAWS:
		return ProviderAWS
	case ProviderAzure:
		return ProviderAzure
	case ProviderAll:
		return ProviderAll
	}

	r := RegionFromZone(region)
	if r == "" {
		return ProviderAll
	}
	if isAWSRegion(r) {
		return ProviderAWS
	}
	if isAzureRegion(r) {
		return ProviderAzure
	}
	return ProviderAll
}

// RegionFromZone extracts the cloud region from an availability zone or returns
// the normalized region unchanged.
//
// Examples:
//   - "us-west-2a"       -> "us-west-2"
//   - "us-gov-west-1b"   -> "us-gov-west-1"
//   - "us-east-1-bos-1a" -> "us-east-1"
//   - "eastus-1"         -> "eastus"
//   - "us-west-2"        -> "us-west-2"
func RegionFromZone(zone string) string {
	z := strings.ToLower(strings.TrimSpace(zone))
	if z == "" {
		return ""
	}

	parts := strings.Split(z, "-")
	// Standard AWS regions (e.g. us-west-2, us-west-2a, us-east-1-bos-1a).
	if len(parts) >= 3 {
		if isAllDigits(parts[2]) {
			return strings.Join(parts[:3], "-")
		}
		if base, ok := stripTrailingZoneLetter(parts[2]); ok {
			return parts[0] + "-" + parts[1] + "-" + base
		}
	}
	// AWS GovCloud / ISO regions (e.g. us-gov-west-1, us-gov-west-1a, us-iso-east-1a).
	if len(parts) >= 4 {
		if isAllDigits(parts[3]) {
			return strings.Join(parts[:4], "-")
		}
		if base, ok := stripTrailingZoneLetter(parts[3]); ok {
			return strings.Join(parts[:3], "-") + "-" + base
		}
	}
	// Azure availability zones (e.g. eastus-1, westus2-3).
	if len(parts) == 2 && isAllDigits(parts[1]) && isAzureRegion(parts[0]) {
		return parts[0]
	}

	return z
}

// ParseAutoFeed auto-detects and parses AWS EC2 (ec2.shop), Azure Retail Prices,
// or flat custom JSON pricing feeds.
func ParseAutoFeed(data []byte) (map[string]InstancePrice, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("decode pricing feed: expected JSON object")
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return nil, fmt.Errorf("decode pricing feed: %w", err)
	}

	if _, hasPrices := probe["Prices"]; hasPrices {
		return ParseAWSFeed(trimmed)
	}
	if _, hasItems := probe["Items"]; hasItems {
		return ParseAzureFeed(trimmed)
	}
	return ParseCustomFeed(trimmed)
}

// ParseAWSFeed parses the zero-IAM public ec2.shop JSON response into AWS
// InstancePrice records (On-Demand + Spot).
func ParseAWSFeed(data []byte) (map[string]InstancePrice, error) {
	var raw struct {
		Prices []struct {
			InstanceType string          `json:"InstanceType"`
			Cost         float64         `json:"Cost"`
			SpotPrice    json.RawMessage `json:"SpotPrice"`
		} `json:"Prices"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode aws pricing feed: %w", err)
	}

	out := make(map[string]InstancePrice, len(raw.Prices))
	for _, item := range raw.Prices {
		key := normalizeKey(item.InstanceType)
		if key == "" || !isPositivePrice(item.Cost) {
			continue
		}
		spot := parseOptionalFloat(item.SpotPrice)
		if !isPositivePrice(spot) {
			spot = 0
		}
		out[key] = InstancePrice{
			OnDemandHourlyUSD: item.Cost,
			SpotHourlyUSD:     spot,
			Provider:          ProviderAWS,
		}
	}
	return out, nil
}

// ParseAzureFeed parses Microsoft's official zero-auth Azure Retail Prices API
// JSON response into Linux VM InstancePrice records (On-Demand + Spot).
func ParseAzureFeed(data []byte) (map[string]InstancePrice, error) {
	var raw struct {
		Items []struct {
			ArmSKUName    string  `json:"armSkuName"`
			SKUName       string  `json:"skuName"`
			ProductName   string  `json:"productName"`
			MeterName     string  `json:"meterName"`
			RetailPrice   float64 `json:"retailPrice"`
			CurrencyCode  string  `json:"currencyCode"`
			UnitOfMeasure string  `json:"unitOfMeasure"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode azure pricing feed: %w", err)
	}

	out := make(map[string]InstancePrice)
	for _, item := range raw.Items {
		if !isPositivePrice(item.RetailPrice) {
			continue
		}
		if item.CurrencyCode != "" && !strings.EqualFold(item.CurrencyCode, "USD") {
			continue
		}
		if item.UnitOfMeasure != "" && !strings.EqualFold(item.UnitOfMeasure, "1 Hour") {
			continue
		}
		prodLower := strings.ToLower(item.ProductName)
		if strings.Contains(prodLower, "windows") {
			continue
		}
		skuLower := strings.ToLower(item.SKUName)
		if strings.Contains(skuLower, "low priority") {
			continue
		}

		name := item.ArmSKUName
		if strings.TrimSpace(name) == "" {
			name = item.SKUName
		}
		key := normalizeKey(name)
		if key == "" {
			continue
		}

		entry := out[key]
		entry.Provider = ProviderAzure
		isSpot := strings.Contains(skuLower, "spot") || strings.Contains(strings.ToLower(item.MeterName), "spot")
		if isSpot {
			if entry.SpotHourlyUSD == 0 || item.RetailPrice < entry.SpotHourlyUSD {
				entry.SpotHourlyUSD = item.RetailPrice
			}
		} else {
			if entry.OnDemandHourlyUSD == 0 || item.RetailPrice < entry.OnDemandHourlyUSD {
				entry.OnDemandHourlyUSD = item.RetailPrice
			}
		}
		out[key] = entry
	}
	return out, nil
}

// ParseCustomFeed parses a flat JSON map of instance type names to
// InstancePrice records (useful for Alibaba Cloud, OCI, GCP, or custom
// enterprise FinOps catalogs).
func ParseCustomFeed(data []byte) (map[string]InstancePrice, error) {
	var raw map[string]InstancePrice
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode custom pricing feed: %w", err)
	}

	out := make(map[string]InstancePrice, len(raw))
	for k, v := range raw {
		key := normalizeKey(k)
		if key == "" {
			continue
		}
		if !isPositivePrice(v.OnDemandHourlyUSD) && !isPositivePrice(v.SpotHourlyUSD) {
			continue
		}
		if !isPositivePrice(v.OnDemandHourlyUSD) {
			v.OnDemandHourlyUSD = 0
		}
		if !isPositivePrice(v.SpotHourlyUSD) {
			v.SpotHourlyUSD = 0
		}
		out[key] = v
	}
	return out, nil
}

func (c *Catalog) saveCache(cachePath, region string, updatedAt time.Time) error {
	c.mu.RLock()
	copyPrices := make(map[string]InstancePrice, len(c.prices))
	for k, v := range c.prices {
		copyPrices[k] = v
	}
	c.mu.RUnlock()

	dir := filepath.Dir(cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create pricing cache dir: %w", err)
	}

	b, err := json.MarshalIndent(pricingSnapshot{
		Version:   1,
		Region:    region,
		UpdatedAt: updatedAt,
		Prices:    copyPrices,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode pricing cache: %w", err)
	}
	b = append(b, '\n')

	tmp, err := os.CreateTemp(dir, ".pricing-cache-*.tmp")
	if err != nil {
		return fmt.Errorf("create pricing cache temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod pricing cache temp file: %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write pricing cache temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync pricing cache temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close pricing cache temp file: %w", err)
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return fmt.Errorf("rename pricing cache file: %w", err)
	}
	cleanup = false
	return nil
}

func validateFeedURL(feedURL string) error {
	u, err := url.Parse(strings.TrimSpace(feedURL))
	if err != nil {
		return fmt.Errorf("invalid pricing feed URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("unsupported pricing feed URL scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("pricing feed URL missing host")
	}
	return nil
}

func buildFeedURL(feedURL, region string) (string, string, error) {
	if err := validateFeedURL(feedURL); err != nil {
		return "", "", err
	}
	u, err := url.Parse(strings.TrimSpace(feedURL))
	if err != nil {
		return "", "", fmt.Errorf("invalid pricing feed URL: %w", err)
	}

	q := u.Query()
	isAzureEndpoint := strings.Contains(strings.ToLower(u.Host), "prices.azure.com") ||
		strings.Contains(strings.ToLower(u.Path), "/api/retail/prices")

	if isAzureEndpoint {
		resolved := region
		if resolved == "" || isAWSRegion(resolved) {
			resolved = DefaultAzureRegion
		}
		if q.Get("$filter") == "" {
			filter := fmt.Sprintf("serviceName eq 'Virtual Machines' and armRegionName eq '%s' and priceType eq 'Consumption'", resolved)
			q.Set("$filter", filter)
			u.RawQuery = q.Encode()
		}
		return u.String(), resolved, nil
	}

	resolved := region
	if resolved == "" {
		resolved = DefaultAWSRegion
	}
	if q.Get("region") == "" {
		q.Set("region", resolved)
		u.RawQuery = q.Encode()
	}
	return u.String(), resolved, nil
}

func parseOptionalFloat(raw json.RawMessage) float64 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}
	var f float64
	if err := json.Unmarshal(trimmed, &f); err == nil {
		return f
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return 0
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return f
}

func isPositivePrice(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func stripTrailingZoneLetter(s string) (string, bool) {
	if len(s) < 2 {
		return "", false
	}
	last := s[len(s)-1]
	if last < 'a' || last > 'z' {
		return "", false
	}
	base := s[:len(s)-1]
	if !isAllDigits(base) {
		return "", false
	}
	return base, true
}

func isAWSRegion(r string) bool {
	parts := strings.Split(r, "-")
	if len(parts) == 3 && len(parts[0]) == 2 && isAllLetters(parts[0]) && isAllLetters(parts[1]) && isAllDigits(parts[2]) {
		return true
	}
	if len(parts) == 4 && len(parts[0]) == 2 && isAllLetters(parts[0]) && isAllLetters(parts[1]) && isAllLetters(parts[2]) && isAllDigits(parts[3]) {
		return true
	}
	return false
}

func isAzureRegion(r string) bool {
	if len(r) < 4 || strings.Contains(r, "-") {
		return false
	}
	hasLetter := false
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c >= 'a' && c <= 'z':
			hasLetter = true
		case c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return hasLetter
}

func isAllLetters(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}
