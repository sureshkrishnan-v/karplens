package pricing_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sureshkrishnan-v/karplens/internal/pricing"
)

func TestNewEmbeddedCatalog(t *testing.T) {
	t.Parallel()

	cat := pricing.NewEmbeddedCatalog()
	if cat.Len() < 90 {
		t.Fatalf("expected embedded catalog to have at least 90 entries, got %d", cat.Len())
	}

	requiredInstances := []struct {
		instanceType string
		provider     string
	}{
		{"m6i.large", "aws"},
		{"m6i.16xlarge", "aws"},
		{"m7i.xlarge", "aws"},
		{"m6g.medium", "aws"},
		{"m7g.4xlarge", "aws"},
		{"m8g.medium", "aws"},
		{"m8g.xlarge", "aws"},
		{"m8g.16xlarge", "aws"},
		{"m8gd.medium", "aws"},
		{"m8gd.2xlarge", "aws"},
		{"m8gd.16xlarge", "aws"},
		{"c6i.xlarge", "aws"},
		{"c7i.8xlarge", "aws"},
		{"c6g.medium", "aws"},
		{"c7g.16xlarge", "aws"},
		{"c8g.medium", "aws"},
		{"c8g.4xlarge", "aws"},
		{"c8g.16xlarge", "aws"},
		{"r6i.2xlarge", "aws"},
		{"r7i.4xlarge", "aws"},
		{"r6g.medium", "aws"},
		{"r8g.medium", "aws"},
		{"r8g.large", "aws"},
		{"r8g.16xlarge", "aws"},
		{"m6a.large", "aws"},
		{"m6a.xlarge", "aws"},
		{"m6a.16xlarge", "aws"},
		{"m7a.medium", "aws"},
		{"m7a.2xlarge", "aws"},
		{"m7a.16xlarge", "aws"},
		{"c6a.large", "aws"},
		{"c6a.4xlarge", "aws"},
		{"c6a.16xlarge", "aws"},
		{"r6a.large", "aws"},
		{"r6a.4xlarge", "aws"},
		{"r6a.16xlarge", "aws"},
		{"i4i.large", "aws"},
		{"i4i.4xlarge", "aws"},
		{"i4i.16xlarge", "aws"},
		{"i7i.large", "aws"},
		{"i7i.4xlarge", "aws"},
		{"i7i.16xlarge", "aws"},
		{"t3.medium", "aws"},
		{"t3a.2xlarge", "aws"},
		{"g5.xlarge", "aws"},
		{"g6.4xlarge", "aws"},
		{"Standard_D2s_v5", "azure"},
		{"Standard_D4s_v5", "azure"},
		{"Standard_D8s_v5", "azure"},
		{"Standard_D16s_v5", "azure"},
		{"Standard_E4s_v5", "azure"},
		{"Standard_NC24ads_A100_v4", "azure"},
	}

	for _, req := range requiredInstances {
		t.Run(req.instanceType, func(t *testing.T) {
			t.Parallel()
			p, ok := cat.Lookup(req.instanceType)
			if !ok {
				t.Fatalf("expected %q to exist in embedded catalog", req.instanceType)
			}
			if p.Provider != req.provider {
				t.Errorf("provider for %q = %q, want %q", req.instanceType, p.Provider, req.provider)
			}
			if p.OnDemandHourlyUSD <= 0 {
				t.Errorf("on-demand rate for %q = %v, want > 0", req.instanceType, p.OnDemandHourlyUSD)
			}
			if p.SpotHourlyUSD <= 0 || p.SpotHourlyUSD >= p.OnDemandHourlyUSD {
				t.Errorf("spot rate for %q = %v, want 0 < spot < on-demand (%v)",
					req.instanceType, p.SpotHourlyUSD, p.OnDemandHourlyUSD)
			}
		})
	}
}

func TestCatalogHourlyRate(t *testing.T) {
	t.Parallel()

	cat := pricing.NewEmbeddedCatalog()

	cases := []struct {
		name         string
		instanceType string
		capacityType string
		wantRate     float64
		wantOK       bool
	}{
		{
			name:         "aws on-demand exact",
			instanceType: "m6i.xlarge",
			capacityType: "on-demand",
			wantRate:     0.192,
			wantOK:       true,
		},
		{
			name:         "aws spot exact",
			instanceType: "m6i.xlarge",
			capacityType: "spot",
			wantRate:     0.067,
			wantOK:       true,
		},
		{
			name:         "case insensitive instance and spot",
			instanceType: "  M6I.XLARGE ",
			capacityType: " SPOT ",
			wantRate:     0.067,
			wantOK:       true,
		},
		{
			name:         "empty capacity defaults to on-demand",
			instanceType: "c6i.xlarge",
			capacityType: "",
			wantRate:     0.17,
			wantOK:       true,
		},
		{
			name:         "unknown capacity defaults to on-demand",
			instanceType: "c6i.xlarge",
			capacityType: "reserved",
			wantRate:     0.17,
			wantOK:       true,
		},
		{
			name:         "azure case insensitive",
			instanceType: "standard_d4s_v5",
			capacityType: "on-demand",
			wantRate:     0.192,
			wantOK:       true,
		},
		{
			name:         "azure gpu spot",
			instanceType: "STANDARD_NC24ADS_A100_V4",
			capacityType: "spot",
			wantRate:     1.47,
			wantOK:       true,
		},
		{
			name:         "unknown instance type",
			instanceType: "x99.superlarge",
			capacityType: "on-demand",
			wantRate:     0,
			wantOK:       false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := cat.HourlyRate(tc.instanceType, tc.capacityType)
			if ok != tc.wantOK {
				t.Fatalf("HourlyRate(%q, %q) ok = %v, want %v", tc.instanceType, tc.capacityType, ok, tc.wantOK)
			}
			if got != tc.wantRate {
				t.Errorf("HourlyRate(%q, %q) = %v, want %v", tc.instanceType, tc.capacityType, got, tc.wantRate)
			}
		})
	}
}

func TestCatalogZeroAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilCat *pricing.Catalog
	zeroCat := &pricing.Catalog{}

	for _, tc := range []struct {
		name string
		cat  *pricing.Catalog
	}{
		{name: "nil catalog", cat: nilCat},
		{name: "zero catalog", cat: zeroCat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.cat.Len() != 0 {
				t.Errorf("Len() = %d, want 0", tc.cat.Len())
			}
			if _, ok := tc.cat.Lookup("m6i.xlarge"); ok {
				t.Errorf("Lookup should return false")
			}
			if rate, ok := tc.cat.HourlyRate("m6i.xlarge", "spot"); ok || rate != 0 {
				t.Errorf("HourlyRate = (%v, %v), want (0, false)", rate, ok)
			}
		})
	}
}

func TestLoadCatalogAndCustomEntries(t *testing.T) {
	t.Parallel()

	if _, err := pricing.LoadCatalog([]byte("{invalid")); err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}

	cat := pricing.NewCatalog(map[string]pricing.InstancePrice{
		"":              {OnDemandHourlyUSD: 1.0, SpotHourlyUSD: 0.5, Provider: "aws"},
		"Custom.Large":  {OnDemandHourlyUSD: 0.50, SpotHourlyUSD: 0, Provider: "custom"},
		"Custom.XLarge": {OnDemandHourlyUSD: 1.00, SpotHourlyUSD: 0.40, Provider: "custom"},
	})
	if cat.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", cat.Len())
	}

	// Zero SpotHourlyUSD falls back to OnDemandHourlyUSD.
	rate, ok := cat.HourlyRate("custom.large", "spot")
	if !ok || rate != 0.50 {
		t.Errorf("HourlyRate fallback = (%v, %v), want (0.50, true)", rate, ok)
	}
	rate, ok = cat.HourlyRate("custom.xlarge", "spot")
	if !ok || rate != 0.40 {
		t.Errorf("HourlyRate spot = (%v, %v), want (0.40, true)", rate, ok)
	}
}

func TestRefreshFromURL_AWSFeedAndOfflineCacheReload(t *testing.T) {
	t.Parallel()

	var gotRegion, gotAccept, gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRegion = r.URL.Query().Get("region")
		gotAccept = r.Header.Get("Accept")
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Prices": [
				{"InstanceType": "m6i.xlarge", "Cost": 0.215, "SpotPrice": "0.0812"},
				{"InstanceType": "c7g.2xlarge", "Cost": 0.29, "SpotPrice": 0.11},
				{"InstanceType": "p4d.24xlarge", "Cost": 32.77, "SpotPrice": "NA"},
				{"InstanceType": "", "Cost": 1.0, "SpotPrice": "0.5"},
				{"InstanceType": "bad.zero", "Cost": 0, "SpotPrice": "0.1"}
			]
		}`))
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "sub", "pricing-cache.json")
	cat := pricing.NewEmbeddedCatalog()

	if err := cat.RefreshFromURL(context.Background(), srv.URL, "us-west-2a", cachePath); err != nil {
		t.Fatalf("RefreshFromURL failed: %v", err)
	}
	if gotRegion != "us-west-2" {
		t.Errorf("query region = %q, want %q", gotRegion, "us-west-2")
	}
	if gotAccept != "application/json" {
		t.Errorf("Accept header = %q, want application/json", gotAccept)
	}
	if gotUA != "karplens" {
		t.Errorf("User-Agent header = %q, want karplens", gotUA)
	}

	// Verify updated AWS rates and preserved embedded Azure entries.
	if rate, ok := cat.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.215 {
		t.Errorf("m6i.xlarge on-demand = (%v, %v), want (0.215, true)", rate, ok)
	}
	if rate, ok := cat.HourlyRate("m6i.xlarge", "spot"); !ok || rate != 0.0812 {
		t.Errorf("m6i.xlarge spot = (%v, %v), want (0.0812, true)", rate, ok)
	}
	if rate, ok := cat.HourlyRate("c7g.2xlarge", "spot"); !ok || rate != 0.11 {
		t.Errorf("c7g.2xlarge spot = (%v, %v), want (0.11, true)", rate, ok)
	}
	// SpotPrice "NA" falls back to On-Demand.
	if rate, ok := cat.HourlyRate("p4d.24xlarge", "spot"); !ok || rate != 32.77 {
		t.Errorf("p4d.24xlarge spot fallback = (%v, %v), want (32.77, true)", rate, ok)
	}
	if _, ok := cat.Lookup("bad.zero"); ok {
		t.Errorf("bad.zero with Cost=0 should be skipped")
	}
	if _, ok := cat.Lookup("Standard_D4s_v5"); !ok {
		t.Errorf("embedded Azure entry Standard_D4s_v5 should remain intact")
	}

	// Verify atomic cache file permissions (0600).
	info, err := os.Stat(cachePath)
	if err != nil {
		t.Fatalf("stat cachePath: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("cache file permissions = %04o, want 0600", perm)
	}

	// Reload strictly offline and verify cached us-west-2 rates overlay embedded baseline.
	reloaded := pricing.LoadWithCache(cachePath, "us-west-2", true)
	if rate, ok := reloaded.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.215 {
		t.Errorf("offline reload m6i.xlarge on-demand = (%v, %v), want (0.215, true)", rate, ok)
	}
	if rate, ok := reloaded.HourlyRate("m6i.xlarge", "spot"); !ok || rate != 0.0812 {
		t.Errorf("offline reload m6i.xlarge spot = (%v, %v), want (0.0812, true)", rate, ok)
	}
}

func TestRefreshFromURL_AzureFeed(t *testing.T) {
	t.Parallel()

	var gotFilter string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotFilter = r.URL.Query().Get("$filter")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"BillingCurrency": "USD",
			"Items": [
				{
					"armSkuName": "Standard_D4s_v5",
					"skuName": "Standard_D4s_v5",
					"productName": "Virtual Machines Dsv5 Series",
					"meterName": "D4s v5",
					"retailPrice": 0.224,
					"currencyCode": "USD",
					"unitOfMeasure": "1 Hour"
				},
				{
					"armSkuName": "Standard_D4s_v5",
					"skuName": "Standard_D4s_v5 Spot",
					"productName": "Virtual Machines Dsv5 Series",
					"meterName": "D4s v5 Spot",
					"retailPrice": 0.049,
					"currencyCode": "USD",
					"unitOfMeasure": "1 Hour"
				},
				{
					"armSkuName": "Standard_D4s_v5",
					"skuName": "Standard_D4s_v5",
					"productName": "Virtual Machines Dsv5 Series Windows",
					"meterName": "D4s v5",
					"retailPrice": 0.408,
					"currencyCode": "USD",
					"unitOfMeasure": "1 Hour"
				},
				{
					"armSkuName": "Standard_D4s_v5",
					"skuName": "Standard_D4s_v5 Low Priority",
					"productName": "Virtual Machines Dsv5 Series",
					"meterName": "D4s v5 Low Priority",
					"retailPrice": 0.031,
					"currencyCode": "USD",
					"unitOfMeasure": "1 Hour"
				},
				{
					"armSkuName": "Standard_E8s_v5",
					"skuName": "Standard_E8s_v5",
					"productName": "Virtual Machines Esv5 Series",
					"meterName": "E8s v5",
					"retailPrice": 0.55,
					"currencyCode": "EUR",
					"unitOfMeasure": "1 Hour"
				},
				{
					"armSkuName": "Standard_F4s_v2",
					"skuName": "Standard_F4s_v2",
					"productName": "Virtual Machines Fsv2 Series",
					"meterName": "F4s v2",
					"retailPrice": 0.18,
					"currencyCode": "USD",
					"unitOfMeasure": "1 Month"
				}
			]
		}`))
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "azure-cache.json")
	cat := pricing.NewEmbeddedCatalog()

	azureURL := srv.URL + "/api/retail/prices"
	if err := cat.RefreshFromURL(context.Background(), azureURL, "westeurope", cachePath); err != nil {
		t.Fatalf("Azure RefreshFromURL failed: %v", err)
	}
	if !strings.Contains(gotFilter, "armRegionName eq 'westeurope'") {
		t.Errorf("Azure $filter = %q, want region westeurope", gotFilter)
	}

	p, ok := cat.Lookup("Standard_D4s_v5")
	if !ok {
		t.Fatal("Standard_D4s_v5 missing after Azure refresh")
	}
	if p.Provider != pricing.ProviderAzure {
		t.Errorf("Provider = %q, want %q", p.Provider, pricing.ProviderAzure)
	}
	if p.OnDemandHourlyUSD != 0.224 {
		t.Errorf("OnDemandHourlyUSD = %v, want 0.224 (Windows 0.408 must be ignored)", p.OnDemandHourlyUSD)
	}
	if p.SpotHourlyUSD != 0.049 {
		t.Errorf("SpotHourlyUSD = %v, want 0.049 (Low Priority 0.031 must be ignored)", p.SpotHourlyUSD)
	}

	// Non-USD and non-hourly entries must not override embedded values.
	if rate, _ := cat.HourlyRate("Standard_E8s_v5", "on-demand"); rate == 0.55 {
		t.Errorf("EUR entry should have been skipped")
	}
	if _, ok := cat.Lookup("Standard_F4s_v2"); ok {
		t.Errorf("non-hourly Standard_F4s_v2 should have been skipped")
	}

	reloaded := pricing.LoadWithCache(cachePath, "westeurope", true)
	if rate, ok := reloaded.HourlyRate("Standard_D4s_v5", "spot"); !ok || rate != 0.049 {
		t.Errorf("offline reload Azure spot = (%v, %v), want (0.049, true)", rate, ok)
	}
}

func TestRefreshFromURL_CustomFeedAndParser(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ecs.g7.xlarge": {"onDemandHourlyUSD": 0.24, "spotHourlyUSD": 0.08, "provider": "alibaba"},
			"VM.Standard.E4.Flex": {"onDemandHourlyUSD": 0.12, "spotHourlyUSD": 0.06, "provider": "oci"}
		}`))
	}))
	defer srv.Close()

	cat := pricing.NewEmbeddedCatalog()
	if err := cat.RefreshFromURL(context.Background(), srv.URL, "cn-hangzhou", ""); err != nil {
		t.Fatalf("custom RefreshFromURL failed: %v", err)
	}
	if rate, ok := cat.HourlyRate("ecs.g7.xlarge", "spot"); !ok || rate != 0.08 {
		t.Errorf("alibaba spot = (%v, %v), want (0.08, true)", rate, ok)
	}
	if p, ok := cat.Lookup("VM.Standard.E4.Flex"); !ok || p.Provider != "oci" || p.OnDemandHourlyUSD != 0.12 {
		t.Errorf("oci lookup = (%+v, %v), want provider=oci onDemand=0.12", p, ok)
	}

	// Custom FeedParser plug-in.
	customSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"custom": 0.42}`))
	}))
	defer customSrv.Close()

	err := cat.RefreshWithParser(context.Background(), customSrv.URL, "custom-1", "", func(data []byte) (map[string]pricing.InstancePrice, error) {
		var m map[string]float64
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, err
		}
		return map[string]pricing.InstancePrice{
			"n2-standard-4": {OnDemandHourlyUSD: m["custom"], Provider: "gcp"},
		}, nil
	})
	if err != nil {
		t.Fatalf("RefreshWithParser failed: %v", err)
	}
	if rate, ok := cat.HourlyRate("n2-standard-4", "on-demand"); !ok || rate != 0.42 {
		t.Errorf("custom parser rate = (%v, %v), want (0.42, true)", rate, ok)
	}
}

func TestRefreshFromURL_Errors(t *testing.T) {
	t.Parallel()

	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(srv500.Close)

	srvRedirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1/blocked", http.StatusFound)
	}))
	t.Cleanup(srvRedirect.Close)

	srvCorrupt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{not valid json"))
	}))
	t.Cleanup(srvCorrupt.Close)

	srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Prices": []}`))
	}))
	t.Cleanup(srvEmpty.Close)

	srvOversize := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("a", 1024*1024)
		for i := 0; i < 9; i++ {
			_, _ = w.Write([]byte(chunk))
		}
	}))
	t.Cleanup(srvOversize.Close)

	cases := []struct {
		name    string
		cat     *pricing.Catalog
		url     string
		wantErr string
	}{
		{name: "nil catalog", cat: nil, url: srv500.URL, wantErr: "nil catalog"},
		{name: "unsupported scheme", cat: pricing.NewEmbeddedCatalog(), url: "file:///etc/passwd", wantErr: "unsupported"},
		{name: "missing host", cat: pricing.NewEmbeddedCatalog(), url: "https://", wantErr: "missing host"},
		{name: "http 500", cat: pricing.NewEmbeddedCatalog(), url: srv500.URL, wantErr: "HTTP 500"},
		{name: "redirect blocked", cat: pricing.NewEmbeddedCatalog(), url: srvRedirect.URL, wantErr: "HTTP 302"},
		{name: "corrupt json", cat: pricing.NewEmbeddedCatalog(), url: srvCorrupt.URL, wantErr: "decode"},
		{name: "empty feed", cat: pricing.NewEmbeddedCatalog(), url: srvEmpty.URL, wantErr: "zero valid"},
		{name: "oversize feed", cat: pricing.NewEmbeddedCatalog(), url: srvOversize.URL, wantErr: "exceeds"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cat.RefreshFromURL(context.Background(), tc.url, "us-east-1", "")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}

	t.Run("nil parser", func(t *testing.T) {
		t.Parallel()
		cat := pricing.NewEmbeddedCatalog()
		if err := cat.RefreshWithParser(context.Background(), srv500.URL, "us-east-1", "", nil); err == nil {
			t.Fatal("expected error for nil parser, got nil")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cat := pricing.NewEmbeddedCatalog()
		if err := cat.RefreshFromURL(ctx, srv500.URL, "us-east-1", ""); err == nil {
			t.Fatal("expected error for canceled context, got nil")
		}
	})
}

func TestLoadWithCache_EdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("missing cache offline uses embedded baseline", func(t *testing.T) {
		t.Parallel()
		cat := pricing.LoadWithCache(filepath.Join(t.TempDir(), "nonexistent.json"), "us-east-1", true)
		if rate, ok := cat.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.192 {
			t.Errorf("baseline m6i.xlarge = (%v, %v), want (0.192, true)", rate, ok)
		}
	})

	t.Run("corrupt cache offline falls back cleanly", func(t *testing.T) {
		t.Parallel()
		cachePath := filepath.Join(t.TempDir(), "corrupt.json")
		if err := os.WriteFile(cachePath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("write corrupt cache: %v", err)
		}
		cat := pricing.LoadWithCache(cachePath, "us-east-1", true)
		if rate, ok := cat.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.192 {
			t.Errorf("baseline m6i.xlarge = (%v, %v), want (0.192, true)", rate, ok)
		}
	})

	t.Run("mismatched region cache is not overlaid", func(t *testing.T) {
		t.Parallel()
		cachePath := filepath.Join(t.TempDir(), "eu-cache.json")
		payload := map[string]any{
			"version":   1,
			"region":    "eu-central-1",
			"updatedAt": time.Now().UTC(),
			"prices": map[string]pricing.InstancePrice{
				"m6i.xlarge": {OnDemandHourlyUSD: 0.999, SpotHourlyUSD: 0.500, Provider: "aws"},
			},
		}
		b, _ := json.Marshal(payload)
		if err := os.WriteFile(cachePath, b, 0o600); err != nil {
			t.Fatalf("write cache: %v", err)
		}

		// Requesting us-west-2 must NOT overlay eu-central-1 rates.
		cat := pricing.LoadWithCache(cachePath, "us-west-2", true)
		if rate, ok := cat.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.192 {
			t.Errorf("mismatched region overlaid: got (%v, %v), want embedded (0.192, true)", rate, ok)
		}

		// Requesting eu-central-1 with fresh cache and offline=false overlays immediately with zero network.
		catFresh := pricing.LoadWithCache(cachePath, "eu-central-1", false)
		if rate, ok := catFresh.HourlyRate("m6i.xlarge", "on-demand"); !ok || rate != 0.999 {
			t.Errorf("matching fresh cache = (%v, %v), want (0.999, true)", rate, ok)
		}
	})

	t.Run("default cache path", func(t *testing.T) {
		t.Parallel()
		p := pricing.DefaultCachePath()
		if p != "" && !strings.HasSuffix(p, filepath.Join(".karplens", "pricing-cache.json")) {
			t.Errorf("DefaultCachePath() = %q, want suffix .karplens/pricing-cache.json", p)
		}
	})

	t.Run("missing cache online performs bounded sync refresh", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"Prices": [
					{"InstanceType": "m8g.xlarge", "Cost": 0.199, "SpotPrice": "0.065"}
				]
			}`))
		}))
		t.Cleanup(srv.Close)

		cachePath := filepath.Join(t.TempDir(), "first-run.json")
		cat := pricing.LoadWithCacheForTest(cachePath, "us-east-1", false, srv.URL, srv.URL, 2*time.Second)
		if rate, ok := cat.HourlyRate("m8g.xlarge", "on-demand"); !ok || rate != 0.199 {
			t.Fatalf("first-run sync m8g.xlarge = (%v, %v), want (0.199, true)", rate, ok)
		}
		if _, err := os.Stat(cachePath); err != nil {
			t.Fatalf("expected first-run sync to persist cachePath: %v", err)
		}
	})

	t.Run("missing cache online falls back to embedded on timeout", func(t *testing.T) {
		t.Parallel()
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(func() {
			close(done)
			srv.Close()
		})

		cachePath := filepath.Join(t.TempDir(), "timeout.json")
		start := time.Now()
		cat := pricing.LoadWithCacheForTest(cachePath, "us-east-1", false, srv.URL, srv.URL, 150*time.Millisecond)
		elapsed := time.Since(start)
		if elapsed > 2*time.Second {
			t.Fatalf("expected bounded fallback, took %v", elapsed)
		}
		if rate, ok := cat.HourlyRate("m8g.xlarge", "on-demand"); !ok || rate <= 0 {
			t.Fatalf("expected embedded fallback for m8g.xlarge, got (%v, %v)", rate, ok)
		}
	})

	t.Run("stale existing cache refreshes asynchronously", func(t *testing.T) {
		t.Parallel()
		refreshed := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"Prices": [
					{"InstanceType": "m8g.medium", "Cost": 0.055, "SpotPrice": "0.020"}
				]
			}`))
			select {
			case refreshed <- struct{}{}:
			default:
			}
		}))
		t.Cleanup(srv.Close)

		cachePath := filepath.Join(t.TempDir(), "stale.json")
		stalePayload := map[string]any{
			"version":   1,
			"region":    "us-east-1",
			"updatedAt": time.Now().UTC().Add(-48 * time.Hour),
			"prices": map[string]pricing.InstancePrice{
				"m8g.medium": {OnDemandHourlyUSD: 0.044, SpotHourlyUSD: 0.015, Provider: "aws"},
			},
		}
		b, _ := json.Marshal(stalePayload)
		if err := os.WriteFile(cachePath, b, 0o600); err != nil {
			t.Fatalf("write stale cache: %v", err)
		}

		cat := pricing.LoadWithCacheForTest(cachePath, "us-east-1", false, srv.URL, srv.URL, 2*time.Second)
		select {
		case <-refreshed:
		case <-time.After(3 * time.Second):
			t.Fatal("expected async background refresh for stale cache")
		}
		// Give merge a brief moment to complete after HTTP write.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if rate, ok := cat.HourlyRate("m8g.medium", "on-demand"); ok && rate == 0.055 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		rate, ok := cat.HourlyRate("m8g.medium", "on-demand")
		t.Fatalf("expected async refresh to update m8g.medium to 0.055, got (%v, %v)", rate, ok)
	})
}

func TestRegionFromZone(t *testing.T) {
	t.Parallel()

	cases := []struct {
		zone string
		want string
	}{
		{"us-west-2a", "us-west-2"},
		{"us-east-1f", "us-east-1"},
		{"eu-central-1b", "eu-central-1"},
		{"ap-southeast-2c", "ap-southeast-2"},
		{"us-gov-west-1a", "us-gov-west-1"},
		{"us-iso-east-1b", "us-iso-east-1"},
		{"us-east-1-bos-1a", "us-east-1"},
		{"us-east-1-wl1-bos-wlz-1", "us-east-1"},
		{"us-west-2", "us-west-2"},
		{"eastus-1", "eastus"},
		{"westus2-3", "westus2"},
		{"westeurope", "westeurope"},
		{"  US-WEST-2A  ", "us-west-2"},
		{"", ""},
	}

	for _, tc := range cases {
		t.Run(tc.zone, func(t *testing.T) {
			t.Parallel()
			if got := pricing.RegionFromZone(tc.zone); got != tc.want {
				t.Errorf("RegionFromZone(%q) = %q, want %q", tc.zone, got, tc.want)
			}
		})
	}
}

func TestDetectProvider(t *testing.T) {
	t.Parallel()

	cases := []struct {
		provider string
		region   string
		want     string
	}{
		{"aws", "", pricing.ProviderAWS},
		{"AZURE", "", pricing.ProviderAzure},
		{"all", "us-east-1", pricing.ProviderAll},
		{"", "us-east-1", pricing.ProviderAWS},
		{"", "us-west-2a", pricing.ProviderAWS},
		{"", "us-gov-west-1a", pricing.ProviderAWS},
		{"", "cn-north-1", pricing.ProviderAWS},
		{"", "eastus", pricing.ProviderAzure},
		{"", "westus2-1", pricing.ProviderAzure},
		{"", "westeurope", pricing.ProviderAzure},
		{"", "", pricing.ProviderAll},
		{"", "custom-region-x", pricing.ProviderAll},
	}

	for _, tc := range cases {
		t.Run(tc.provider+"/"+tc.region, func(t *testing.T) {
			t.Parallel()
			if got := pricing.DetectProvider(tc.provider, tc.region); got != tc.want {
				t.Errorf("DetectProvider(%q, %q) = %q, want %q", tc.provider, tc.region, got, tc.want)
			}
		})
	}
}

func TestConcurrentHourlyRateAndRefresh(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Prices": [
				{"InstanceType": "m6i.xlarge", "Cost": 0.205, "SpotPrice": "0.075"},
				{"InstanceType": "c6i.xlarge", "Cost": 0.180, "SpotPrice": "0.062"}
			]
		}`))
	}))
	defer srv.Close()

	cat := pricing.NewEmbeddedCatalog()
	cachePath := filepath.Join(t.TempDir(), "race-cache.json")

	var wg sync.WaitGroup
	// Concurrent readers.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, _ = cat.HourlyRate("m6i.xlarge", "spot")
				_, _ = cat.Lookup("c6i.xlarge")
				_ = cat.Len()
			}
		}()
	}
	// Concurrent refreshers.
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if err := cat.RefreshFromURL(context.Background(), srv.URL, "us-east-1", cachePath); err != nil {
					t.Errorf("concurrent RefreshFromURL failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if rate, ok := cat.HourlyRate("m6i.xlarge", "spot"); !ok || rate != 0.075 {
		t.Errorf("post-race m6i.xlarge spot = (%v, %v), want (0.075, true)", rate, ok)
	}
}
