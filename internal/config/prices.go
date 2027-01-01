package config

import (
	"fmt"
	"log"
	"strings"
)

// Price lists.
const (
	ProviderAWS      = "aws"
	ProviderScaleway = "scaleway"
)

// Where the price list in use comes from.
const (
	PricesFromSettings = "settings"
	PricesFromNodes    = "nodes"
	PricesFromDefault  = "default" // not set, and the nodes do not say
)

const (
	defaultAWSRegion    = "eu-west-1"
	defaultScalewayZone = "fr-par-1"
)

// Place is where a node runs. Cloud is the scheme of its provider ID, such as
// "aws", "scaleway", "gce" or "azure".
type Place struct{ Cloud, Region, Zone string }

// cloudsWithoutPrices are the ones to name when nodes run there.
var cloudsWithoutPrices = map[string]string{"gce": "Google Cloud", "azure": "Azure"}

// SettlePrices picks the price list: what is set counts, and what is not comes
// from where most nodes run. Call it once, before prices are read; places is
// empty when the nodes could not be read.
func (c *Config) SettlePrices(places []Place) {
	cloud := most(places, func(p Place) string { return p.Cloud })
	in := func(cloud string, of func(Place) string) string {
		return most(places, func(p Place) string {
			if p.Cloud != cloud {
				return ""
			}
			return of(p)
		})
	}
	region := func(p Place) string { return p.Region }
	zone := func(p Place) string { return p.Zone }

	if c.PricingProvider != "" && c.PricingProvider != ProviderAWS && c.PricingProvider != ProviderScaleway {
		log.Printf("Warning: PRICING_PROVIDER %q is not known; using where the nodes run", c.PricingProvider)
		c.PricingProvider = ""
	}
	providerSet := c.PricingProvider != ""
	if !providerSet {
		c.PricingProvider = ProviderAWS
		if cloud == ProviderScaleway {
			c.PricingProvider = ProviderScaleway
		}
	}

	location, found, fallback := &c.AWSRegion, in(ProviderAWS, region), defaultAWSRegion
	if c.OnScaleway() {
		location, found, fallback = &c.ScalewayZone, in(ProviderScaleway, zone), defaultScalewayZone
	}
	switch {
	case *location != "":
		c.PricesFrom = PricesFromSettings
	case found != "":
		*location, c.PricesFrom = found, PricesFromNodes
		// Without AWS_REGION the AWS SDK has no region for Bedrock either.
		if c.LLMProvider == "bedrock" && c.LLMAWSRegion == "" && !c.OnScaleway() {
			c.LLMAWSRegion = found
		}
	default:
		*location, c.PricesFrom = fallback, PricesFromDefault
	}
	// The other list is not in use, but its place is never empty.
	if c.AWSRegion == "" {
		c.AWSRegion = defaultAWSRegion
	}
	if c.ScalewayZone == "" {
		c.ScalewayZone = defaultScalewayZone
	}
	c.PricesWarning = c.pricesWarning(cloud, in(ProviderAWS, region), in(ProviderScaleway, region))
}

// pricesWarning says when the prices are not those of where the nodes run.
func (c *Config) pricesWarning(cloud, awsRegion, scalewayRegion string) string {
	if name := cloudsWithoutPrices[cloud]; name != "" {
		return fmt.Sprintf("The nodes run on %s, which has no price list here yet, so they have no price.", name)
	}
	switch {
	case cloud == ProviderScaleway && !c.OnScaleway():
		return "The nodes run on Scaleway, but the prices are set to those of AWS. Leave PRICING_PROVIDER (config.pricing.provider of the chart) empty to use the ones of the nodes."
	case cloud == ProviderAWS && c.OnScaleway():
		return "The nodes run on AWS, but the prices are set to those of Scaleway. Leave PRICING_PROVIDER (config.pricing.provider of the chart) empty to use the ones of the nodes."
	case cloud == ProviderAWS && awsRegion != "" && awsRegion != c.AWSRegion:
		return fmt.Sprintf("The nodes run in %s, but the prices are set to those of %s. Leave AWS_REGION (config.aws.region of the chart) empty to use the ones of the nodes.", awsRegion, c.AWSRegion)
	case cloud == ProviderScaleway && scalewayRegion != "" && !strings.HasPrefix(c.ScalewayZone, scalewayRegion+"-"):
		return fmt.Sprintf("The nodes run in %s, but the prices are set to those of %s. Leave SCALEWAY_ZONE (config.pricing.scalewayZone of the chart) empty to use the ones of the nodes.", scalewayRegion, c.ScalewayZone)
	}
	return ""
}

// most is the value that most places have, the first by name of those that tie.
func most(places []Place, of func(Place) string) string {
	count := map[string]int{}
	best := ""
	for _, p := range places {
		if v := of(p); v != "" {
			count[v]++
		}
	}
	for v, n := range count {
		if n > count[best] || (n == count[best] && v < best) {
			best = v
		}
	}
	return best
}
