package footprintestimate

import "strings"

// Emission factors per generation source, in g CO2e per kWh.
//
// The base is the median lifecycle emissions of IPCC AR5 WGIII Annex III,
// Table A.III.2. That table has no lignite or oil: those are the fuel's
// default combustion factor (IPCC 2006 Guidelines, Vol. 2, Table 2.2) at an
// assumed plant efficiency of 38%, so without the fuel's extraction.
const (
	gHardCoal   = 820
	gGas        = 490
	gBiomass    = 230
	gSolar      = 48 // utility scale
	gGeothermal = 38
	gHydro      = 24
	gNuclear    = 12
	gOffshore   = 12
	gOnshore    = 11

	gLignite = 101.0 * 3.6 / 0.38 // 101 kg CO2/GJ
	gOil     = 77.4 * 3.6 / 0.38  // 77.4 kg CO2/GJ, residual fuel oil
)

// gridFactors is keyed by Energy-Charts' source identifiers.
var gridFactors = map[string]float64{
	"nuclear":                   gNuclear,
	"hydro_run_of_river":        gHydro,
	"hydro_water_reservoir":     gHydro,
	"wind_onshore":              gOnshore,
	"wind_offshore":             gOffshore,
	"solar":                     gSolar,
	"biomass":                   gBiomass,
	"geothermal":                gGeothermal,
	"fossil_gas":                gGas,
	"fossil_hard_coal":          gHardCoal,
	"fossil_coal_derived_gas":   gHardCoal, // counted as the coal it comes from
	"fossil_brown_coal_lignite": gLignite,
	"fossil_peat":               gLignite, // the closest fuel with a factor
	"fossil_oil":                gOil,
}

// notGeneration reports series that are not electricity being generated:
// demand, trade, shares, and storage, whose electricity was counted when it
// was first generated.
func notGeneration(id string) bool {
	switch id {
	case "load", "residual_load", "cross_border_electricity_trading", "battery":
		return true
	}
	return strings.HasPrefix(id, "hydro_pumped_storage") || strings.HasSuffix(id, "_consumption") || strings.HasPrefix(id, "renewable_share")
}

// maxUnknownShare is how much of a day's generation may come from sources
// without a factor ("others", "waste"). They are left out of the average;
// above this the average no longer describes the grid.
const maxUnknownShare = 0.15
