package awspricing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func product(sku, family, attrs string) string {
	return fmt.Sprintf(`%q:{"sku":%q,"productFamily":%q,"attributes":{"operatingSystem":"Linux","tenancy":"Shared","preInstalledSw":"NA","capacitystatus":"Used","currentGeneration":"Yes","processorArchitecture":"64-bit",%s}}`, sku, sku, family, attrs)
}

func term(sku, currency, price string) string {
	return fmt.Sprintf(`%q:{"%s.T":{"offerTermCode":"T","priceDimensions":{"%s.T.D":{"unit":"Hrs","pricePerUnit":{%q:%q}}},"termAttributes":{}}}`, sku, sku, sku, currency, price)
}

// The shape of the real index: productFamily sits beside the attributes, and
// Graviton types are "64-bit" like the rest.
func testIndex() string {
	const ireland = `"location":"EU (Ireland)",`
	return `{"formatVersion":"v1.0","products":{` + strings.Join([]string{
		product("M6I", "Compute Instance", ireland+`"instanceType":"m6i.xlarge","vcpu":"4","memory":"16 GiB","physicalProcessor":"Intel Xeon 8375C (Ice Lake)"`),
		product("C7G", "Compute Instance", ireland+`"instanceType":"c7g.12xlarge","vcpu":"48","memory":"96 GiB","physicalProcessor":"AWS Graviton3 Processor"`),
		product("G5", "Compute Instance", ireland+`"instanceType":"g5.xlarge","vcpu":"4","memory":"16 GiB","gpu":"1","physicalProcessor":"AMD EPYC 7R32"`),
		product("U7", "Compute Instance", ireland+`"instanceType":"x8g.48xlarge","vcpu":"192","memory":"3,072 GiB","physicalProcessor":"AWS Graviton4 Processor"`),
		product("METAL", "Compute Instance (bare metal)", ireland+`"instanceType":"m6i.metal","vcpu":"128","memory":"512 GiB","physicalProcessor":"Intel"`),
		product("OTHER", "Compute Instance", `"location":"US East (N. Virginia)","instanceType":"m5.large","vcpu":"2","memory":"8 GiB","physicalProcessor":"Intel"`),
		strings.Replace(product("WIN", "Compute Instance", ireland+`"instanceType":"m6i.xlarge","vcpu":"4","memory":"16 GiB","physicalProcessor":"Intel"`), "Linux", "Windows", 1),
		strings.Replace(product("OLD", "Compute Instance", ireland+`"instanceType":"m1.large","vcpu":"2","memory":"7.5 GiB","physicalProcessor":"Intel"`), `"currentGeneration":"Yes"`, `"currentGeneration":"No"`, 1),
		`"GP3":{"sku":"GP3","productFamily":"Storage","attributes":{"location":"EU (Ireland)","volumeApiName":"gp3","usagetype":"EU-EBS:VolumeUsage.gp3"}}`,
		`"GP3M":{"sku":"GP3M","productFamily":"Storage","attributes":{"location":"EU (Ireland)","volumeApiName":"gp3","usagetype":"EU-EBS:VolumeUsage.MULTI_AZ_1.gp3"}}`,
		`"GP3A":{"sku":"GP3A","productFamily":"Storage","attributes":{"location":"EU (Ireland)","volumeApiName":"gp3a","usagetype":"EU-EBS:VolumeConsumedUsage.gp3a"}}`,
		`"SC1":{"sku":"SC1","productFamily":"Storage","attributes":{"location":"US East (N. Virginia)","volumeApiName":"sc1","usagetype":"EBS:VolumeUsage.sc1"}}`,
		`"NAT":{"sku":"NAT","productFamily":"NAT Gateway","attributes":{"location":"EU (Ireland)","usagetype":"EU-NatGateway-Bytes"}}`,
		`"NATH":{"sku":"NATH","productFamily":"NAT Gateway","attributes":{"location":"EU (Ireland)","usagetype":"EU-NatGateway-Hours"}}`,
	}, ",") + `},"terms":{"OnDemand":{` + strings.Join([]string{
		term("WIN", "USD", "0.398"), term("M6I", "USD", "0.214"), term("C7G", "USD", "1.86"),
		term("GP3", "USD", "0.088"), term("GP3M", "USD", "0.176"), term("GP3A", "USD", "0.09"), term("SC1", "USD", "0.015"), term("NAT", "USD", "0.045"), term("NATH", "USD", "0.05"),
	}, ",") + `},"Reserved":{`
	// Cut here on purpose: the reserved prices must never be read.
}

func testCatalogClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return &Client{baseURL: server.URL, region: "eu-west-1", longHttpClient: server.Client(), cache: map[string]cachedPrice{}}
}

func TestAvailableInstanceTypesFromTheIndex(t *testing.T) {
	c := testCatalogClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex())) })
	for arch, want := range map[string][]string{
		"amd64":  {"m6i.xlarge"},
		"x86_64": {"m6i.xlarge"},
		"arm64":  {"c7g.12xlarge", "x8g.48xlarge"},
		"":       {"c7g.12xlarge", "m6i.xlarge", "x8g.48xlarge"},
	} {
		got, err := c.GetAvailableEC2InstanceTypes(context.Background(), arch)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("types for %q = %v, %v; want %v", arch, got, err, want)
		}
	}

	if spec, ok := c.InstanceSpec("c7g.12xlarge"); !ok || spec.VCPU != 48 || spec.MemoryGiB != 96 || spec.OnDemandPrice != 1.86 {
		t.Errorf("c7g.12xlarge = %+v, %v", spec, ok)
	}
	if spec, _ := c.InstanceSpec("x8g.48xlarge"); spec.MemoryGiB != 3072 {
		t.Errorf("memory with a thousands separator = %v, want 3072", spec.MemoryGiB)
	}
	// Prices come from the catalog without credentials; not the Windows one.
	if price, err := c.GetProductPrice(context.Background(), "m6i.xlarge", "on-demand"); err != nil || price != 0.214 {
		t.Errorf("on-demand price = %v, %v; want 0.214", price, err)
	}
}

func TestCatalogIsDownloadedOnce(t *testing.T) {
	var hits atomic.Int32
	c := testCatalogClient(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte(testIndex()))
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.GetAvailableEC2InstanceTypes(context.Background(), "arm64"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Errorf("downloads = %d, want 1", hits.Load())
	}
}

func TestCatalogFailureIsNotRetriedAtOnce(t *testing.T) {
	var hits atomic.Int32
	c := testCatalogClient(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	for range 3 {
		if _, err := c.GetAvailableEC2InstanceTypes(context.Background(), ""); err == nil {
			t.Fatal("want an error")
		}
	}
	if hits.Load() != 1 {
		t.Errorf("downloads = %d, want 1", hits.Load())
	}
}

func TestCallersDoNotEachWaitForASlowLoad(t *testing.T) {
	release := make(chan struct{})
	c := testCatalogClient(t, func(w http.ResponseWriter, _ *http.Request) { <-release })
	defer close(release)
	c.catalogLoad = &catalogLoad{started: time.Now().Add(-catalogMaxWait), done: make(chan struct{})}

	start := time.Now()
	if _, err := c.GetAvailableEC2InstanceTypes(context.Background(), ""); !errors.Is(err, ErrCatalogLoading) {
		t.Errorf("error = %v, want ErrCatalogLoading", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("waited %s for a load already past its wait", took)
	}
}

// Only what is billed by the size of the volume, in the region.
func TestVolumePricesFromTheIndex(t *testing.T) {
	c := testCatalogClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(testIndex())) })
	prices, err := c.VolumePrices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]float64{"gp3": 0.088}; !reflect.DeepEqual(prices, want) {
		t.Errorf("prices = %v, want %v", prices, want)
	}
	if nat := c.loadedCatalog().nat; nat != 0.045 {
		t.Errorf("a GB through a NAT gateway = %v", nat)
	}
}
