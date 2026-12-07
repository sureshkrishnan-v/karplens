// Package pricing provides an offline-first FinOps instance pricing catalog
// with optional 24-hour background refresh from a zero-IAM public EC2 feed.
package pricing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

//go:embed prices_embed.json
var embeddedPricesJSON []byte

// InstancePrice stores estimated hourly USD rates for a cloud instance type.
type InstancePrice struct {
	OnDemandHourlyUSD float64 `json:"onDemandHourlyUSD"`
	SpotHourlyUSD     float64 `json:"spotHourlyUSD"`
	Provider          string  `json:"provider"`
}

// Catalog provides thread-safe, case-insensitive lookups of hourly instance rates.
// Its zero value is safe to use and reports all instance types as unknown.
type Catalog struct {
	mu        sync.RWMutex
	prices    map[string]InstancePrice
	region    string
	updatedAt time.Time
}

// NewEmbeddedCatalog loads the compile-time embedded offline pricing catalog.
func NewEmbeddedCatalog() *Catalog {
	cat, err := LoadCatalog(embeddedPricesJSON)
	if err != nil {
		panic(fmt.Sprintf("pricing: invalid embedded catalog: %v", err))
	}
	return cat
}

// LoadCatalog parses a JSON map of instance type names to InstancePrice entries
// into a normalized, case-insensitive Catalog.
func LoadCatalog(data []byte) (*Catalog, error) {
	var raw map[string]InstancePrice
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode pricing catalog: %w", err)
	}
	return NewCatalog(raw), nil
}

// NewCatalog constructs a Catalog from a map of instance type names to prices,
// normalizing keys to lowercase for case-insensitive lookups.
func NewCatalog(entries map[string]InstancePrice) *Catalog {
	prices := make(map[string]InstancePrice, len(entries))
	for k, v := range entries {
		norm := normalizeKey(k)
		if norm == "" {
			continue
		}
		prices[norm] = v
	}
	return &Catalog{prices: prices}
}

// Lookup returns the full InstancePrice record for instanceType using a
// case-insensitive match.
func (c *Catalog) Lookup(instanceType string) (InstancePrice, bool) {
	if c == nil {
		return InstancePrice{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.prices) == 0 {
		return InstancePrice{}, false
	}
	p, ok := c.prices[normalizeKey(instanceType)]
	return p, ok
}

// HourlyRate returns the estimated hourly USD rate for instanceType and
// capacityType using case-insensitive matching. It defaults to On-Demand rates
// unless capacityType is "spot".
func (c *Catalog) HourlyRate(instanceType, capacityType string) (float64, bool) {
	p, ok := c.Lookup(instanceType)
	if !ok {
		return 0, false
	}
	if strings.EqualFold(strings.TrimSpace(capacityType), "spot") && p.SpotHourlyUSD > 0 {
		return p.SpotHourlyUSD, true
	}
	return p.OnDemandHourlyUSD, true
}

// Len returns the number of instance types present in the catalog.
func (c *Catalog) Len() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.prices)
}

func (c *Catalog) merge(incoming map[string]InstancePrice, region string, updatedAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prices == nil {
		c.prices = make(map[string]InstancePrice, len(incoming))
	}
	for k, v := range incoming {
		norm := normalizeKey(k)
		if norm == "" {
			continue
		}
		c.prices[norm] = v
	}
	if region != "" {
		c.region = region
	}
	if !updatedAt.IsZero() {
		c.updatedAt = updatedAt
	}
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
