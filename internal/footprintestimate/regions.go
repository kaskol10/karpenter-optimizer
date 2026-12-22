package footprintestimate

// awsRegion is what the estimate needs to know about a region.
type awsRegion struct {
	// Country is the grid's code at Energy-Charts; "" when there is no usable
	// daily source for it, which leaves the region's nodes out of the estimate.
	Country string
	PUE     float64
	// WUE is litres of water per kWh of the servers. Set for every region with
	// a Country; the others are never estimated.
	WUE float64
}

// awsRegions holds AWS's published power and water usage effectiveness for 2025
// (https://sustainability.aboutamazon.com/products-services/aws-cloud, "AWS
// PUE and WUE" CSV). A region AWS publishes none for has its geography's
// average, marked "average" (after the PUE; "WUE average" when only the water
// figure is missing).
var awsRegions = map[string]awsRegion{
	"eu-central-1": {Country: "de", PUE: 1.24, WUE: 0.17},
	"eu-central-2": {Country: "ch", PUE: 1.11, WUE: 0.05}, // average
	"eu-north-1":   {Country: "se", PUE: 1.09, WUE: 0.02},
	"eu-south-1":   {Country: "it", PUE: 1.11, WUE: 0.05}, // average
	"eu-south-2":   {Country: "es", PUE: 1.06, WUE: 0.12},
	"eu-west-1":    {Country: "ie", PUE: 1.10, WUE: 0.02},
	// No country: Energy-Charts has no nuclear, solar or biomass for the UK,
	// so an average of the rest would be wrong and look right.
	"eu-west-2":      {PUE: 1.23},
	"eu-west-3":      {Country: "fr", PUE: 1.35, WUE: 0.05}, // WUE average
	"eusc-de-east-1": {Country: "de", PUE: 1.11, WUE: 0.05}, // average

	"af-south-1":     {PUE: 1.19},
	"ap-east-1":      {PUE: 1.25}, // average
	"ap-east-2":      {PUE: 1.25}, // average
	"ap-northeast-1": {PUE: 1.25},
	"ap-northeast-2": {PUE: 1.25}, // average
	"ap-northeast-3": {PUE: 1.46},
	"ap-south-1":     {PUE: 1.40},
	"ap-south-2":     {PUE: 1.43},
	"ap-southeast-1": {PUE: 1.30},
	"ap-southeast-2": {PUE: 1.14},
	"ap-southeast-3": {PUE: 1.29},
	"ap-southeast-4": {PUE: 1.07},
	"ap-southeast-5": {PUE: 1.25}, // average
	"ap-southeast-6": {PUE: 1.25}, // average
	"ap-southeast-7": {PUE: 1.38},
	"ca-central-1":   {PUE: 1.19},
	"ca-west-1":      {PUE: 1.13},
	"cn-north-1":     {PUE: 1.25}, // average
	"cn-northwest-1": {PUE: 1.25},
	"il-central-1":   {PUE: 1.27},
	"me-central-1":   {PUE: 1.25},
	"me-south-1":     {PUE: 1.33},
	"mx-central-1":   {PUE: 1.14}, // average
	"sa-east-1":      {PUE: 1.14},
	"us-east-1":      {PUE: 1.15},
	"us-east-2":      {PUE: 1.12},
	"us-gov-east-1":  {PUE: 1.14}, // average
	"us-gov-west-1":  {PUE: 1.14}, // average
	"us-west-1":      {PUE: 1.18},
	"us-west-2":      {PUE: 1.12},
}
