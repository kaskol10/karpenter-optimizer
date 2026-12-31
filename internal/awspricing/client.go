package awspricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/pricing"
	"github.com/aws/aws-sdk-go-v2/service/pricing/types"
	"github.com/aws/smithy-go"
)

// SpotDiscountFactor is the part of its on-demand price that a Spot instance is
// taken to cost when no market price is known: the AWS Pricing API has none.
// It is the median of 2,823 market prices of c, m, r and t types from large to
// 4xlarge in 10 regions, read on 2026-12-29. 8 of 10 were between SpotShareLow
// and SpotShareHigh, rounded. It differs a lot by region: the median was 12% in
// eu-west-3 and 44% in us-east-1.
const (
	SpotDiscountFactor = 0.40
	SpotShareLow       = 0.20
	SpotShareHigh      = 0.50
)

// failedPriceTTL is how long a failed lookup is not repeated.
const failedPriceTTL = 5 * time.Minute

// ErrNoPricingFound indicates that a product is not priced in the target region.
// This is an expected result when an instance type is unavailable regionally.
var ErrNoPricingFound = errors.New("no pricing found")

// getLocationForRegion maps AWS region to Pricing API location format
func getLocationForRegion(region string) string {
	locationMap := map[string]string{
		"us-east-1":      "US East (N. Virginia)",
		"us-east-2":      "US East (Ohio)",
		"us-west-1":      "US West (N. California)",
		"us-west-2":      "US West (Oregon)",
		"af-south-1":     "Africa (Cape Town)",
		"ap-east-1":      "Asia Pacific (Hong Kong)",
		"ap-east-2":      "Asia Pacific (Taipei)",
		"ap-south-1":     "Asia Pacific (Mumbai)",
		"ap-south-2":     "Asia Pacific (Hyderabad)",
		"ap-southeast-1": "Asia Pacific (Singapore)",
		"ap-southeast-2": "Asia Pacific (Sydney)",
		"ap-southeast-3": "Asia Pacific (Jakarta)",
		"ap-southeast-4": "Asia Pacific (Melbourne)",
		"ap-southeast-5": "Asia Pacific (Malaysia)",
		"ap-southeast-6": "Asia Pacific (New Zealand)",
		"ap-southeast-7": "Asia Pacific (Thailand)",
		"ap-northeast-1": "Asia Pacific (Tokyo)",
		"ap-northeast-2": "Asia Pacific (Seoul)",
		"ap-northeast-3": "Asia Pacific (Osaka)",
		"ca-central-1":   "Canada (Central)",
		"ca-west-1":      "Canada West (Calgary)",
		"cn-north-1":     "China (Beijing)",
		"cn-northwest-1": "China (Ningxia)",
		"eu-west-1":      "EU (Ireland)",
		"eu-west-2":      "EU (London)",
		"eu-west-3":      "EU (Paris)",
		"eu-central-1":   "EU (Frankfurt)",
		"eu-central-2":   "Europe (Zurich)",
		"eu-north-1":     "EU (Stockholm)",
		"eu-south-1":     "EU (Milan)",
		"eu-south-2":     "Europe (Spain)",
		"il-central-1":   "Israel (Tel Aviv)",
		"me-central-1":   "Middle East (UAE)",
		"me-south-1":     "Middle East (Bahrain)",
		"mx-central-1":   "Mexico (Central)",
		"sa-east-1":      "South America (Sao Paulo)",
	}

	if location, ok := locationMap[region]; ok {
		return location
	}
	// Default to eu-west-1 location if region not found
	return "EU (Ireland)"
}

// PricingCurrencyForRegion returns the currency used by AWS Pricing for the
// target region. China partition pricing is denominated in CNY; commercial
// partition prices are denominated in USD.
func PricingCurrencyForRegion(region string) string {
	if strings.HasPrefix(region, "cn-") {
		return "CNY"
	}
	return "USD"
}

// pricingAPIEndpoint returns a region-specific endpoint override when the
// Pricing API is hosted outside the standard AWS commercial partition.
func pricingAPIEndpoint(region string) string {
	switch region {
	case "cn-north-1", "cn-northwest-1":
		return "https://api.pricing.cn-northwest-1.amazonaws.com.cn"
	default:
		return ""
	}
}

// pricingAPIRegions returns commercial Pricing API endpoints in preference
// order for the target region. China is a separate partition and must not
// fall back to commercial endpoints.
func pricingAPIRegions(region string) []string {
	if pricingAPIEndpoint(region) != "" {
		return []string{"cn-northwest-1"}
	}

	primary := "us-east-1"
	switch {
	case strings.HasPrefix(region, "ap-"):
		primary = "ap-south-1"
	case strings.HasPrefix(region, "eu-"), strings.HasPrefix(region, "af-"),
		strings.HasPrefix(region, "me-"):
		primary = "eu-central-1"
	}

	ordered := []string{primary}
	for _, candidate := range []string{"us-east-1", "eu-central-1", "ap-south-1"} {
		if candidate != primary {
			ordered = append(ordered, candidate)
		}
	}
	return ordered
}

// isRetryablePricingError reports transient failures that may succeed through
// another endpoint; request and authorization failures are not retried.
func isRetryablePricingError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "Throttling", "ThrottlingException", "TooManyRequestsException",
			"RequestTimeout", "RequestTimeoutException", "PriorRequestNotComplete",
			"InternalError", "InternalFailure", "ServiceUnavailable":
			return true
		}
		var statusErr interface{ HTTPStatusCode() int }
		if errors.As(err, &statusErr) && statusErr.HTTPStatusCode() >= http.StatusInternalServerError {
			return true
		}
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

// pricingIndexBaseURL returns the host serving bulk pricing indexes for a
// region's AWS partition.
func pricingIndexBaseURL(region string) string {
	switch region {
	case "cn-north-1", "cn-northwest-1":
		return "https://pricing.cn-northwest-1.amazonaws.com.cn"
	default:
		return "https://pricing.us-east-1.amazonaws.com"
	}
}

// Client handles AWS Pricing API requests
type Client struct {
	httpClient     *http.Client
	longHttpClient *http.Client // Longer timeout for large downloads (instance types list)
	baseURL        string
	region         string
	cache          map[string]cachedPrice
	cacheMu        sync.RWMutex
	cacheTTL       time.Duration
	catalogMu      sync.Mutex
	catalog        *instanceCatalog // instance types, sizes and on-demand prices; nil until loaded
	catalogLoad    *catalogLoad     // the download in progress, if any
	catalogErr     error            // why the last download failed
	catalogRetryAt time.Time
	pricingClient  *pricing.Client   // AWS SDK Pricing client (REQUIRED)
	pricingClients []*pricing.Client // Ordered regional clients for transient-error failover
	balancers      balancerPrices
	transfer       transferCache
	useGetProducts bool // Always true - GetProducts API is the only option
}

type cachedPrice struct {
	price     float64
	err       error
	expiresAt time.Time
}

// NewClient creates a new AWS Pricing API client
// REQUIRES AWS credentials - uses GetProducts API to query specific instance types
// No fallback to public API (which requires downloading 400MB index)
func NewClient(region, accessKeyID, secretAccessKey, sessionToken string) (*Client, error) {
	if region == "" {
		region = "eu-west-1"
	}

	client := &Client{
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		longHttpClient: &http.Client{
			Timeout: catalogLoadTimeout, // Includes reading the price index
		},
		baseURL:        pricingIndexBaseURL(region),
		region:         region,
		cache:          make(map[string]cachedPrice),
		cacheTTL:       24 * time.Hour, // Cache prices for 24 hours
		useGetProducts: true,           // Always use GetProducts API
	}

	// Initialize AWS SDK clients for the preferred endpoint and its failover
	// peers. The location filter continues to use the target region's prices.
	pricingRegions := pricingAPIRegions(region)
	pricingRegion := pricingRegions[0]

	// Create Pricing client with the correct region endpoint
	// Try explicit credentials first, then default credentials (IAM role, env vars, etc.)
	var pricingCfg aws.Config
	var err error

	// Only use static credentials if both are provided and non-empty
	// Otherwise, use the default credential chain which will pick up:
	// 1. Environment variables (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY)
	// 2. Shared credentials file (~/.aws/credentials)
	// 3. IAM role (if running on EC2/ECS/Lambda)
	if accessKeyID != "" && secretAccessKey != "" &&
		strings.TrimSpace(accessKeyID) != "" && strings.TrimSpace(secretAccessKey) != "" {
		// Use explicit static credentials with pricing region
		// Include session token if provided (for temporary credentials)
		sessionTokenValue := strings.TrimSpace(sessionToken)
		pricingCfg, err = config.LoadDefaultConfig(context.Background(),
			config.WithRegion(pricingRegion),
			config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
				strings.TrimSpace(accessKeyID),
				strings.TrimSpace(secretAccessKey),
				sessionTokenValue,
			)),
		)
	} else {
		// Use default credential chain with pricing region (will pick up env vars automatically)
		// This is the preferred method as it handles all credential sources automatically
		// The AWS SDK will automatically pick up AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, and AWS_SESSION_TOKEN
		pricingCfg, err = config.LoadDefaultConfig(context.Background(),
			config.WithRegion(pricingRegion),
		)
	}

	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w. AWS credentials are required for GetProducts API. "+
			"Set AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, and optionally AWS_SESSION_TOKEN environment variables, "+
			"or configure credentials via ~/.aws/credentials, or use IAM role", err)
	}

	for _, endpointRegion := range pricingRegions {
		regionForClient := endpointRegion
		options := []func(*pricing.Options){func(options *pricing.Options) {
			options.Region = regionForClient
		}}
		if endpoint := pricingAPIEndpoint(region); endpoint != "" {
			options = append(options, func(options *pricing.Options) {
				options.BaseEndpoint = aws.String(endpoint)
			})
		}
		client.pricingClients = append(client.pricingClients,
			pricing.NewFromConfig(pricingCfg, options...))
	}
	client.pricingClient = client.pricingClients[0]
	client.useGetProducts = true

	return client, nil
}

// GetEC2OnDemandPrice retrieves the on-demand hourly price for an EC2 instance type
func (c *Client) GetEC2OnDemandPrice(ctx context.Context, instanceType string) (float64, error) {
	return c.GetProductPrice(ctx, instanceType, "on-demand")
}

// GetProductPrice retrieves the price for a product (on-demand or spot)
func (c *Client) GetProductPrice(ctx context.Context, instanceType, capacityType string) (float64, error) {
	// A loaded catalog already holds the region's on-demand prices.
	if spec, ok := c.InstanceSpec(instanceType); ok && spec.OnDemandPrice > 0 {
		if capacityType == "spot" {
			return spec.OnDemandPrice * SpotDiscountFactor, nil
		}
		return spec.OnDemandPrice, nil
	}

	// Then the cache (avoids API calls for recently queried instance types)
	c.cacheMu.RLock()
	cacheKey := fmt.Sprintf("%s-%s", instanceType, capacityType)
	if cached, ok := c.cache[cacheKey]; ok {
		if time.Now().Before(cached.expiresAt) {
			c.cacheMu.RUnlock()
			return cached.price, cached.err
		}
	}
	c.cacheMu.RUnlock()

	// Use GetProducts API only (requires AWS credentials)
	if !c.useGetProducts || c.pricingClient == nil {
		return 0, fmt.Errorf("AWS credentials not configured. GetProducts API requires AWS credentials (set AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, or use IAM role)")
	}

	// Make API call only if not in cache
	price, err := c.queryGetProducts(ctx, instanceType, capacityType)
	if err != nil {
		if errors.Is(err, ErrNoPricingFound) {
			// Regional unavailability is expected and stable enough to negative-cache.
			c.cacheMu.Lock()
			c.cache[cacheKey] = cachedPrice{err: err, expiresAt: time.Now().Add(c.cacheTTL)}
			c.cacheMu.Unlock()
		} else {
			log.Printf("Warning: Failed to get price for %s (%s): %v", instanceType, capacityType, err)
			// Without credentials or permission every lookup fails, after its
			// retries. A caller that gave up says nothing about the price.
			if ctx.Err() == nil {
				c.cacheMu.Lock()
				c.cache[cacheKey] = cachedPrice{err: err, expiresAt: time.Now().Add(failedPriceTTL)}
				c.cacheMu.Unlock()
			}
		}
		return 0, err
	}

	// Cache the result
	c.cacheMu.Lock()
	c.cache[cacheKey] = cachedPrice{
		price:     price,
		expiresAt: time.Now().Add(c.cacheTTL),
	}
	c.cacheMu.Unlock()

	return price, nil
}

// queryGetProducts uses AWS Pricing API GetProducts endpoint with filters
// This queries only the specific instance type instead of downloading the full 400MB index
func (c *Client) queryGetProducts(ctx context.Context, instanceType, capacityType string) (float64, error) {
	// Use retry logic with exponential backoff for GetProducts API
	// AWS Pricing API GetProducts can be slow and may timeout, especially for first requests
	maxRetries := 3
	backoff := 1 * time.Second // Start with 1 second
	var lastErr error

	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			// Wait before retry with exponential backoff
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(backoff):
				backoff = time.Duration(float64(backoff) * 1.5) // Exponential backoff
				if backoff > 5*time.Second {
					backoff = 5 * time.Second // Cap at 5 seconds
				}
			}
		}

		// Use a longer timeout for GetProducts API (60 seconds per attempt)
		queryCtx, cancel := context.WithTimeout(ctx, 60*time.Second)

		// Map capacity type to AWS Pricing API capacity status
		// For on-demand: Use "Used" capacity status
		// For spot: We'll query on-demand price and apply discount (spot prices are dynamic)
		capacityStatus := "Used" // Used = On-Demand

		// Note: AWS Pricing API doesn't provide real-time spot prices via GetProducts
		// We'll get on-demand price and apply spot discount
		querySpot := capacityType == "spot"

		// Build filters for GetProducts API
		filters := []types.Filter{
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("ServiceCode"),
				Value: aws.String("AmazonEC2"),
			},
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("instanceType"),
				Value: aws.String(instanceType),
			},
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("tenancy"),
				Value: aws.String("Shared"),
			},
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("operatingSystem"),
				Value: aws.String("Linux"),
			},
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("capacitystatus"),
				Value: aws.String(capacityStatus),
			},
			{
				// Without this filter the query also matches SKUs with
				// pre-installed SQL Server (SQL Ent/Std/Web), and with
				// MaxResults=1 the API may return one of those instead of
				// plain Linux (e.g. c5a.8xlarge: $13.376/hr SQL Ent vs
				// $1.376/hr plain Linux in EU (Ireland)).
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("preInstalledSw"),
				Value: aws.String("NA"),
			},
			{
				Type:  types.FilterTypeTermMatch,
				Field: aws.String("location"),
				Value: aws.String(getLocationForRegion(c.region)),
			},
		}

		// Query AWS Pricing API GetProducts
		input := &pricing.GetProductsInput{
			ServiceCode: aws.String("AmazonEC2"),
			Filters:     filters,
			MaxResults:  aws.Int32(1), // We only need one result
		}

		pricingClients := c.pricingClients
		if len(pricingClients) == 0 {
			pricingClients = []*pricing.Client{c.pricingClient}
		}
		clientIndex := attempt
		if clientIndex >= len(pricingClients) {
			clientIndex %= len(pricingClients)
		}
		result, err := pricingClients[clientIndex].GetProducts(queryCtx, input)
		cancel()

		if err == nil {
			// Success! Parse and return the result
			if len(result.PriceList) == 0 {
				return 0, fmt.Errorf("%w for instance type %s", ErrNoPricingFound, instanceType)
			}

			// Parse the first result (should be the only one)
			var productData map[string]interface{}
			if err := json.Unmarshal([]byte(result.PriceList[0]), &productData); err != nil {
				return 0, fmt.Errorf("failed to parse product data: %w", err)
			}

			// AWS GetProducts API response structure:
			// - "product" (singular): Contains product attributes including "sku"
			// - "terms": Contains pricing information keyed by product SKU
			// The product SKU is used as the product ID to look up pricing in terms

			// Extract terms (pricing information)
			terms, ok := productData["terms"].(map[string]interface{})
			if !ok {
				var availableKeys []string
				for k := range productData {
					availableKeys = append(availableKeys, k)
				}
				return 0, fmt.Errorf("terms not found in product data (available keys: %v)", availableKeys)
			}

			// Get product SKU from product section (singular, not plural)
			var productID string
			if productRaw, exists := productData["product"]; exists {
				if productMap, ok := productRaw.(map[string]interface{}); ok {
					if sku, ok := productMap["sku"].(string); ok {
						productID = sku
					} else {
						// Try alternative: sometimes it's in attributes
						if attrs, ok := productMap["attributes"].(map[string]interface{}); ok {
							if sku, ok := attrs["sku"].(string); ok {
								productID = sku
							}
						}
					}
				}
			}

			// Fallback: Try to find product ID from terms keys if product section doesn't have SKU
			if productID == "" {
				// Look for OnDemand terms and use the first product ID found
				if onDemandTerms, ok := terms["OnDemand"].(map[string]interface{}); ok {
					for pid := range onDemandTerms {
						productID = pid
						break
					}
				}
			}

			if productID == "" {
				var availableKeys []string
				for k := range productData {
					availableKeys = append(availableKeys, k)
				}
				return 0, fmt.Errorf("product ID (SKU) not found in product data (available keys: %v)", availableKeys)
			}

			// Extract price (always get on-demand price, then apply spot discount if needed)
			onDemandPrice, err := c.extractPriceFromTerms(terms, productID, "OnDemand")
			if err != nil {
				// Try to find a matching product ID (maybe with different format)
				if onDemandTerms, ok := terms["OnDemand"].(map[string]interface{}); ok {
					for termKey := range onDemandTerms {
						if strings.Contains(termKey, productID) || strings.Contains(productID, termKey) {
							// Try with this key
							if price, err2 := c.extractPriceFromTerms(terms, termKey, "OnDemand"); err2 == nil {
								if querySpot {
									return price * SpotDiscountFactor, nil
								}
								return price, nil
							}
						}
					}
				}
				log.Printf("Warning: Failed to extract price for product ID %s: %v", productID, err)
				return 0, err
			}

			// Apply spot discount if querying for spot instances
			// AWS Pricing API doesn't provide real-time spot prices, so we use a conservative estimate
			if querySpot {
				return onDemandPrice * SpotDiscountFactor, nil
			}

			return onDemandPrice, nil
		}

		lastErr = err
		if isRetryablePricingError(err) {
			continue
		}
		// For other errors (like invalid credentials, invalid parameters, or
		// not found), another endpoint will not help.
		return 0, fmt.Errorf("GetProducts API failed: %w", err)
	}

	return 0, fmt.Errorf("GetProducts API failed after %d retries: %w", maxRetries, lastErr)
}

// extractPriceFromTerms extracts the on-demand price from the terms structure
func (c *Client) extractPriceFromTerms(terms map[string]interface{}, productID, termType string) (float64, error) {
	onDemand, ok := terms["OnDemand"].(map[string]interface{})
	if !ok {
		return 0, fmt.Errorf("OnDemand terms not found in pricing index")
	}

	productTerms, ok := onDemand[productID].(map[string]interface{})
	if !ok {
		// Product ID might have a different format in terms
		// AWS Pricing API sometimes uses just the prefix before the dot, or the full ID
		// Example: product ID might be "4939GKYMFCGUTFGX.JRTCKXETXF" but terms key might be just "4939GKYMFCGUTFGX"

		// Try splitting by dot and using the first part
		if dotIdx := strings.Index(productID, "."); dotIdx > 0 {
			productIDPrefix := productID[:dotIdx]
			if pt, ok := onDemand[productIDPrefix].(map[string]interface{}); ok {
				productTerms = pt
			}
		}

		// If still not found, try to find a similar product ID
		if productTerms == nil {
			productIDPrefix := productID
			if len(productID) > 20 {
				productIDPrefix = productID[:20]
			}
			// Also try without the suffix after dot
			if dotIdx := strings.Index(productIDPrefix, "."); dotIdx > 0 {
				productIDPrefix = productIDPrefix[:dotIdx]
			}

			// Search for product IDs that start with the same prefix
			for pid := range onDemand {
				// Try exact prefix match
				if strings.HasPrefix(pid, productIDPrefix) {
					if pt, ok := onDemand[pid].(map[string]interface{}); ok {
						productTerms = pt
						productID = pid // Use the found product ID
						break
					}
				}
				// Also try if the term key contains our product ID prefix
				if strings.Contains(pid, productIDPrefix) {
					if pt, ok := onDemand[pid].(map[string]interface{}); ok {
						productTerms = pt
						productID = pid
						break
					}
				}
			}
		}

		if productTerms == nil {
			return 0, fmt.Errorf("product terms not found for %s (searched %d OnDemand products)", productID, len(onDemand))
		}
	}

	// productTerms is a map where keys can be:
	// - Term codes (like "JRTCKXETXF") - these are nested term objects
	// - Direct keys like "sku", "effectiveDate", "offerTermCode", "termAttributes", "priceDimensions"
	// The GetProducts API response structure has priceDimensions directly in productTerms

	// First, try to get priceDimensions directly from productTerms
	if priceDimensionsRaw, ok := productTerms["priceDimensions"]; ok {
		if priceDimensions, ok := priceDimensionsRaw.(map[string]interface{}); ok {
			// Extract price from these dimensions
			for _, priceData := range priceDimensions {
				if price, err := c.extractPriceFromDimension(priceData); err == nil && price > 0 {
					return price, nil
				}
			}
		}
	}

	// Fallback: iterate through productTerms looking for term objects with priceDimensions
	for _, termData := range productTerms {
		termMap, ok := termData.(map[string]interface{})
		if !ok {
			// Skip non-map values (like "sku", "effectiveDate" which are strings)
			continue
		}

		priceDimensions, ok := termMap["priceDimensions"].(map[string]interface{})
		if !ok {
			continue
		}

		// priceDimensions is a map where keys are dimension codes
		// Each value contains the actual price information
		for dimCode, priceData := range priceDimensions {
			priceMap, ok := priceData.(map[string]interface{})
			if !ok {
				continue
			}

			pricePerUnit, ok := priceMap["pricePerUnit"].(map[string]interface{})
			if !ok {
				log.Printf("Debug: pricePerUnit not found in dimension %s, available keys: %v", dimCode, func() []string {
					var keys []string
					for k := range priceMap {
						keys = append(keys, k)
					}
					return keys
				}())
				continue
			}

			currency := PricingCurrencyForRegion(c.region)
			if unitPrice, ok := pricePerUnit[currency].(string); ok {
				var price float64
				if _, err := fmt.Sscanf(unitPrice, "%f", &price); err == nil && price > 0 {
					return price, nil
				}
			}
		}
	}

	return 0, fmt.Errorf("could not extract price for product %s (checked %d term codes)", productID, len(productTerms))
}

// extractPriceFromDimension extracts price from a single price dimension object
func (c *Client) extractPriceFromDimension(priceData interface{}) (float64, error) {
	priceMap, ok := priceData.(map[string]interface{})
	if !ok {
		return 0, fmt.Errorf("price dimension is not a map, type: %T", priceData)
	}

	pricePerUnit, ok := priceMap["pricePerUnit"].(map[string]interface{})
	if !ok {
		var keys []string
		for k := range priceMap {
			keys = append(keys, k)
		}
		return 0, fmt.Errorf("pricePerUnit not found in dimension, available keys: %v", keys)
	}

	currency := PricingCurrencyForRegion(c.region)
	if unitPrice, ok := pricePerUnit[currency].(string); ok {
		var price float64
		_, err := fmt.Sscanf(unitPrice, "%f", &price)
		if err == nil && price > 0 {
			return price, nil
		}
		return 0, fmt.Errorf("failed to parse %s price string '%s': %v", currency, unitPrice, err)
	}

	// Log available currencies for debugging
	var currencies []string
	for k := range pricePerUnit {
		currencies = append(currencies, k)
	}
	return 0, fmt.Errorf("%s not found in pricePerUnit, available currencies: %v", currency, currencies)
}

// QueryPricingAPIWithFilters queries AWS Pricing API with specific filters
// This is an alternative method that uses the GetProducts API endpoint
func (c *Client) QueryPricingAPIWithFilters(ctx context.Context, instanceType string) (float64, error) {
	// Use AWS Pricing API GetProducts endpoint
	// This requires proper AWS credentials, but provides more accurate results
	apiURL := fmt.Sprintf("%s/offers/v1.0/aws/AmazonEC2/current/%s/index.json", c.baseURL, c.region)

	// Build query parameters
	params := url.Values{}
	params.Set("FormatVersion", "aws_v1")
	params.Set("ServiceCode", "AmazonEC2")

	req, err := http.NewRequestWithContext(ctx, "GET", apiURL+"?"+params.Encode(), nil)
	if err != nil {
		return 0, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to query pricing API: %w", err)
	}
	defer func() {
		_ = resp.Body.Close() // Ignore close errors
	}()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("pricing API returned status %d: %s", resp.StatusCode, string(body))
	}

	// Parse response (same as queryPricingAPI)
	var pricingIndex struct {
		Products map[string]interface{} `json:"products"`
		Terms    map[string]interface{} `json:"terms"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&pricingIndex); err != nil {
		return 0, fmt.Errorf("failed to decode pricing response: %w", err)
	}

	// Search for instance type and extract price
	instanceTypeLower := strings.ToLower(instanceType)
	for productID, productData := range pricingIndex.Products {
		productMap, ok := productData.(map[string]interface{})
		if !ok {
			continue
		}

		attributes, ok := productMap["attributes"].(map[string]interface{})
		if !ok {
			continue
		}

		if instType, ok := attributes["instanceType"].(string); ok {
			if strings.ToLower(instType) == instanceTypeLower {
				return c.extractPriceFromTerms(pricingIndex.Terms, productID, "OnDemand")
			}
		}
	}

	return 0, fmt.Errorf("instance type %s not found", instanceType)
}
