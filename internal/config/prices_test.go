package config

import (
	"strings"
	"testing"
)

func TestSettlePrices(t *testing.T) {
	aws := func(region string) Place { return Place{"aws", region, region + "a"} }
	scw := func(zone string) Place { return Place{"scaleway", "fr-par", zone} }
	for name, tt := range map[string]struct {
		set                Config
		nodes              []Place
		provider, at, from string
		warning            string // part of it; "" = none
	}{
		"AWS, nothing set":           {Config{}, []Place{aws("us-east-2"), aws("us-east-2"), aws("eu-west-1")}, "aws", "us-east-2", "nodes", ""},
		"Scaleway, nothing set":      {Config{}, []Place{scw("fr-par-1"), scw("fr-par-2"), scw("fr-par-2")}, "scaleway", "fr-par-2", "nodes", ""},
		"AWS_REGION on Scaleway":     {Config{AWSRegion: "eu-west-1"}, []Place{scw("fr-par-1")}, "scaleway", "fr-par-1", "nodes", ""},
		"a zone set in the region":   {Config{PricingProvider: "scaleway", ScalewayZone: "fr-par-2"}, []Place{scw("fr-par-1")}, "scaleway", "fr-par-2", "settings", ""},
		"another region set":         {Config{PricingProvider: "scaleway", ScalewayZone: "nl-ams-1"}, []Place{scw("fr-par-1")}, "scaleway", "nl-ams-1", "settings", "run in fr-par,"},
		"another AWS region set":     {Config{AWSRegion: "eu-west-1"}, []Place{aws("us-east-2")}, "aws", "eu-west-1", "settings", "run in us-east-2,"},
		"the right AWS region set":   {Config{PricingProvider: "aws", AWSRegion: "eu-west-1"}, []Place{aws("eu-west-1")}, "aws", "eu-west-1", "settings", ""},
		"AWS set on Scaleway":        {Config{PricingProvider: "aws"}, []Place{scw("fr-par-1")}, "aws", "eu-west-1", "default", "run on Scaleway"},
		"Scaleway set on AWS":        {Config{PricingProvider: "scaleway"}, []Place{aws("eu-west-1")}, "scaleway", "fr-par-1", "default", "run on AWS"},
		"nodes not read":             {Config{}, nil, "aws", "eu-west-1", "default", ""},
		"a cloud of its own":         {Config{}, []Place{{Cloud: "kind"}}, "aws", "eu-west-1", "default", ""},
		"a cloud without a list":     {Config{}, []Place{{"gce", "europe-west1", "europe-west1-b"}}, "aws", "eu-west-1", "default", "Google Cloud"},
		"a provider that is a typo":  {Config{PricingProvider: "scaleways"}, []Place{scw("fr-par-1")}, "scaleway", "fr-par-1", "nodes", ""},
		"a tie is the first by name": {Config{}, []Place{aws("us-west-2"), aws("us-east-1")}, "aws", "us-east-1", "nodes", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := tt.set
			c.SettlePrices(tt.nodes)
			at := c.AWSRegion
			if c.OnScaleway() {
				at = c.ScalewayZone
			}
			if c.PricingProvider != tt.provider || at != tt.at || c.PricesFrom != tt.from {
				t.Errorf("got %s %s from %s", c.PricingProvider, at, c.PricesFrom)
			}
			if (tt.warning == "") != (c.PricesWarning == "") || !strings.Contains(c.PricesWarning, tt.warning) {
				t.Errorf("warning = %q, want %q", c.PricesWarning, tt.warning)
			}
			if c.AWSRegion == "" || c.ScalewayZone == "" {
				t.Error("a place is empty")
			}
		})
	}
}
