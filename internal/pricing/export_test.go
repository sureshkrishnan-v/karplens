package pricing

import "time"

// LoadWithCacheForTest exposes loadWithCache for deterministic httptest-backed
// unit tests in package pricing_test without making real network calls.
func LoadWithCacheForTest(cachePath, region string, offline bool, awsURL, azureURL string, syncTimeout time.Duration) *Catalog {
	return loadWithCache(cachePath, region, offline, awsURL, azureURL, syncTimeout)
}
