package awspricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// catalogTTL is how long a loaded catalog is served before it is refreshed.
	catalogTTL = 24 * time.Hour
	// catalogRetryAfter spaces out downloads after a failed one.
	catalogRetryAfter = 10 * time.Minute
	// catalogLoadTimeout bounds one download. The index is hundreds of MB, and
	// parsing it under a small CPU limit takes minutes.
	catalogLoadTimeout = 15 * time.Minute
	// catalogMaxWait is how long callers wait for a load, counted from its
	// start. Later callers of the same load do not wait again.
	catalogMaxWait = 30 * time.Second
)

// ErrCatalogLoading means the instance catalog is still being downloaded.
var ErrCatalogLoading = errors.New("instance catalog is still loading")

// InstanceSpec is what the price index says about one EC2 instance type.
type InstanceSpec struct {
	Architecture      string // amd64 or arm64
	VCPU              float64
	MemoryGiB         float64
	OnDemandPrice     float64 // Linux, shared tenancy, per hour; 0 when not listed
	HasGPU            bool
	CurrentGeneration bool
}

type instanceCatalog struct {
	specs map[string]InstanceSpec
	// volumes is the price of a GiB of EBS storage for a month, by type (gp3).
	volumes map[string]float64
	// nat is the price of a GB through a NAT gateway.
	nat       float64
	expiresAt time.Time
}

// catalogLoad is one download shared by every caller that arrives during it.
type catalogLoad struct {
	started time.Time
	done    chan struct{}
	err     error // set before done is closed
}

// loadedCatalog returns the catalog when one is in memory. It never downloads.
func (c *Client) loadedCatalog() *instanceCatalog {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	return c.catalog
}

// InstanceSpec returns the size of an instance type from the catalog. ok is
// false for unknown types and while no catalog is loaded.
func (c *Client) InstanceSpec(instanceType string) (spec InstanceSpec, ok bool) {
	cat := c.loadedCatalog()
	if cat == nil {
		return InstanceSpec{}, false
	}
	spec, ok = cat.specs[strings.ToLower(instanceType)]
	return spec, ok
}

// getCatalog returns the instance catalog. The download runs in the background,
// detached from ctx, so a request that gives up does not waste it. An expired
// catalog is served while its replacement loads.
func (c *Client) getCatalog(ctx context.Context) (*instanceCatalog, error) {
	c.catalogMu.Lock()
	if c.catalog != nil && time.Now().Before(c.catalog.expiresAt) {
		defer c.catalogMu.Unlock()
		return c.catalog, nil
	}
	if c.catalogLoad == nil {
		if time.Now().Before(c.catalogRetryAt) {
			defer c.catalogMu.Unlock()
			if c.catalog != nil {
				return c.catalog, nil
			}
			return nil, c.catalogErr
		}
		load := &catalogLoad{started: time.Now(), done: make(chan struct{})}
		c.catalogLoad = load
		go c.runCatalogLoad(load)
	}
	stale, load := c.catalog, c.catalogLoad
	c.catalogMu.Unlock()
	if stale != nil {
		return stale, nil
	}

	wait := time.NewTimer(time.Until(load.started.Add(catalogMaxWait)))
	defer wait.Stop()
	select {
	case <-load.done:
		if load.err != nil {
			return nil, load.err
		}
		return c.loadedCatalog(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-wait.C:
		return nil, ErrCatalogLoading
	}
}

func (c *Client) runCatalogLoad(load *catalogLoad) {
	ctx, cancel := context.WithTimeout(context.Background(), catalogLoadTimeout)
	defer cancel()
	cat, err := c.downloadCatalog(ctx)

	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	if err != nil {
		load.err = err
		c.catalogErr = err
		c.catalogRetryAt = time.Now().Add(catalogRetryAfter)
		log.Printf("Warning: could not load the EC2 instance catalog: %v", err)
	} else {
		cat.expiresAt = time.Now().Add(catalogTTL)
		c.catalog = cat
		log.Printf("Loaded %d EC2 instance types for %s in %s", len(cat.specs), c.region, time.Since(load.started).Round(time.Second))
	}
	c.catalogLoad = nil
	close(load.done)
}

func (c *Client) downloadCatalog(ctx context.Context) (*instanceCatalog, error) {
	url := fmt.Sprintf("%s/offers/v1.0/aws/AmazonEC2/current/%s/index.json", c.baseURL, c.region)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	resp, err := c.longHttpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to download the price index: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("price index returned status %d", resp.StatusCode)
	}
	cat, err := parseCatalog(resp.Body, getLocationForRegion(c.region), PricingCurrencyForRegion(c.region))
	if err != nil {
		return nil, fmt.Errorf("failed to parse the price index: %w", err)
	}
	if len(cat.specs) == 0 {
		return nil, fmt.Errorf("price index has no Linux instance types for %s", c.region)
	}
	return cat, nil
}

type indexProduct struct {
	ProductFamily string `json:"productFamily"`
	Attributes    struct {
		InstanceType      string `json:"instanceType"`
		Location          string `json:"location"`
		OperatingSystem   string `json:"operatingSystem"`
		Tenancy           string `json:"tenancy"`
		PreInstalledSw    string `json:"preInstalledSw"`
		CapacityStatus    string `json:"capacitystatus"`
		PhysicalProcessor string `json:"physicalProcessor"`
		VCPU              string `json:"vcpu"`
		Memory            string `json:"memory"`
		GPU               string `json:"gpu"`
		CurrentGeneration string `json:"currentGeneration"`
		VolumeAPIName     string `json:"volumeApiName"`
		UsageType         string `json:"usagetype"`
	} `json:"attributes"`
}

type indexTerm struct {
	PriceDimensions map[string]struct {
		PricePerUnit map[string]string `json:"pricePerUnit"`
	} `json:"priceDimensions"`
}

// parseCatalog reads the price index as a stream, holding one product at a
// time: decoded whole, the index needs over 1 GiB. It relies on the order AWS
// writes it in (products, then terms with OnDemand before Reserved) to stop
// before the reserved prices, which are 40% of the file.
func parseCatalog(r io.Reader, location, currency string) (*instanceCatalog, error) {
	dec := json.NewDecoder(r)
	specs := make(map[string]InstanceSpec)
	typeBySKU := make(map[string]string)
	volumes := make(map[string]float64)
	volumeBySKU := make(map[string]string)
	natSKU, nat := make(map[string]bool), 0.0

	err := eachKey(dec, func(section string) error {
		switch section {
		case "products":
			return eachKey(dec, func(sku string) error {
				var p indexProduct
				if err := dec.Decode(&p); err != nil {
					return err
				}
				a := p.Attributes
				// Only storage billed by the size of the volume: "VolumeUsage.gp3",
				// not the types billed by what is written to them, nor volumes
				// copied to a second zone, which have the same name and cost double.
				if p.ProductFamily == "Storage" && a.Location == location && a.VolumeAPIName != "" && strings.Contains(a.UsageType, "EBS:VolumeUsage") && !strings.Contains(a.UsageType, "MULTI_AZ") {
					volumeBySKU[sku] = strings.ToLower(a.VolumeAPIName)
					return nil
				}
				if p.ProductFamily == "NAT Gateway" && a.Location == location && natUsage.MatchString(a.UsageType) {
					natSKU[sku] = true
					return nil
				}
				// The same SKU filters as queryGetProducts: plain Linux, shared
				// tenancy, no bundled software, not a capacity reservation.
				if p.ProductFamily != "Compute Instance" || a.InstanceType == "" || a.Location != location ||
					a.OperatingSystem != "Linux" || a.Tenancy != "Shared" || a.PreInstalledSw != "NA" || a.CapacityStatus != "Used" {
					return nil
				}
				vcpu, _ := strconv.ParseFloat(a.VCPU, 64)
				memory, _ := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSuffix(a.Memory, " GiB"), ",", ""), 64)
				if vcpu <= 0 || memory <= 0 {
					return nil
				}
				// processorArchitecture is "64-bit" for Graviton and x86 alike;
				// only the processor name tells them apart.
				arch := "amd64"
				if strings.Contains(a.PhysicalProcessor, "Graviton") {
					arch = "arm64"
				}
				it := strings.ToLower(a.InstanceType)
				specs[it] = InstanceSpec{
					Architecture:      arch,
					VCPU:              vcpu,
					MemoryGiB:         memory,
					HasGPU:            a.GPU != "" && a.GPU != "0" && a.GPU != "NA",
					CurrentGeneration: a.CurrentGeneration == "Yes",
				}
				typeBySKU[sku] = it
				return nil
			})
		case "terms":
			return eachKey(dec, func(kind string) error {
				if kind != "OnDemand" {
					return errStopParsing
				}
				return eachKey(dec, func(sku string) error {
					it, wanted := typeBySKU[sku]
					volume, isVolume := volumeBySKU[sku]
					if !wanted && !isVolume && !natSKU[sku] {
						return skipValue(dec)
					}
					var terms map[string]indexTerm
					if err := dec.Decode(&terms); err != nil {
						return err
					}
					for _, term := range terms {
						for _, dim := range term.PriceDimensions {
							if price, err := strconv.ParseFloat(dim.PricePerUnit[currency], 64); err == nil && price > 0 {
								if natSKU[sku] {
									nat = max(nat, price)
									continue
								}
								if isVolume {
									volumes[volume] = max(volumes[volume], price)
									continue
								}
								spec := specs[it]
								spec.OnDemandPrice = price
								specs[it] = spec
							}
						}
					}
					return nil
				})
			})
		default:
			return skipValue(dec)
		}
	})
	if err != nil && !errors.Is(err, errStopParsing) {
		return nil, err
	}
	return &instanceCatalog{specs: specs, volumes: volumes, nat: nat}, nil
}

var errStopParsing = errors.New("stop parsing")

// eachKey reads a JSON object from dec and calls fn after each key. fn must
// read exactly the key's value.
func eachKey(dec *json.Decoder, fn func(key string) error) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("expected an object, got %v", tok)
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := tok.(string)
		if !ok {
			return fmt.Errorf("expected a key, got %v", tok)
		}
		if err := fn(key); err != nil {
			return err
		}
	}
	_, err = dec.Token() // closing brace
	return err
}

// skipValue reads one value and drops it.
func skipValue(dec *json.Decoder) error {
	var skipped struct{}
	err := dec.Decode(&skipped)
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) { // a string or number: read, nothing to keep
		return nil
	}
	return err
}

// VolumePrices is the list price of a GiB of EBS storage for a month, by type
// (gp3). It comes with the instance catalog, so the first call may start its
// download; provisioned IOPS, throughput and snapshots are billed apart.
func (c *Client) VolumePrices(ctx context.Context) (map[string]float64, error) {
	cat, err := c.getCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return cat.volumes, nil
}

// GetAvailableEC2InstanceTypes lists the current-generation instance types
// offered in the region for an architecture ("" for all), without GPU types.
func (c *Client) GetAvailableEC2InstanceTypes(ctx context.Context, architecture string) ([]string, error) {
	cat, err := c.getCatalog(ctx)
	if err != nil {
		return nil, err
	}
	arch := strings.ToLower(architecture)
	if arch == "x86_64" {
		arch = "amd64"
	}
	var types []string
	for it, spec := range cat.specs {
		if spec.HasGPU || !spec.CurrentGeneration || (arch != "" && spec.Architecture != arch) {
			continue
		}
		types = append(types, it)
	}
	sort.Strings(types)
	return types, nil
}
