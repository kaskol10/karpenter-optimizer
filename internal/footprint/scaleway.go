package footprint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ScalewayDefaultURL is Scaleway's public API.
const ScalewayDefaultURL = "https://api.scaleway.com"

// Scaleway reads the Environmental Footprint API
// (GET /environmental-footprint/v1alpha1/data/query). The API key needs the
// EnvironmentalImpactReadOnly permission set and nothing else.
//
// Scaleway calculates these figures (ADEME method: manufacturing, data
// centre overhead and the country's daily energy mix). It publishes a day
// the day after, and may revise it later.
type Scaleway struct {
	// BaseURL defaults to ScalewayDefaultURL.
	BaseURL        string
	SecretKey      string
	OrganizationID string
	// ProjectIDs limits the data to these projects; empty means every
	// project of the organization.
	ProjectIDs []string
	Client     *http.Client
}

func (s *Scaleway) Name() string { return "scaleway" }

// InstanceSKU is how Scaleway names an Instance type in a zone: the type in
// lower case with underscores ("GPU-TYPE-2-80G" in "fr-par-2" is
// "/instance/server/gpu_type_2_80g/fr-par-2").
func (s *Scaleway) InstanceSKU(instanceType, zone string) string {
	if instanceType == "" || zone == "" {
		return ""
	}
	return "/instance/server/" + strings.ToLower(strings.ReplaceAll(instanceType, "-", "_")) + "/" + zone
}

type scalewayImpact struct {
	KgCO2e  float64 `json:"kg_co2_equivalent"`
	M3Water float64 `json:"m3_water_usage"`
}

type scalewaySKU struct {
	SKU      string          `json:"sku"`
	Impact   *scalewayImpact `json:"total_sku_impact"`
	Category string          `json:"product_category"`
}

type scalewayQuery struct {
	Projects []struct {
		ProjectID string `json:"project_id"`
		Regions   []struct {
			Region string        `json:"region"`
			SKUs   []scalewaySKU `json:"skus"`
			Zones  []struct {
				Zone string        `json:"zone"`
				SKUs []scalewaySKU `json:"skus"`
			} `json:"zones"`
		} `json:"regions"`
	} `json:"projects"`
}

// Day asks for the 24 hours of one UTC day. A day Scaleway has not
// published yet comes back with no projects.
func (s *Scaleway) Day(ctx context.Context, day time.Time) ([]Row, bool, error) {
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	q := url.Values{}
	q.Set("organization_id", s.OrganizationID)
	q.Set("start_date", start.Format(time.RFC3339))
	q.Set("end_date", start.AddDate(0, 0, 1).Format(time.RFC3339))
	for _, id := range s.ProjectIDs {
		q.Add("project_ids", id)
	}
	base := s.BaseURL
	if base == "" {
		base = ScalewayDefaultURL
	}
	endpoint := strings.TrimRight(base, "/") + "/environmental-footprint/v1alpha1/data/query?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("X-Auth-Token", s.SecretKey)
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		// A failed request's error quotes the URL, which names the
		// organization: keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, false, fmt.Errorf("footprint: scaleway: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, false, fmt.Errorf("footprint: scaleway: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("footprint: scaleway: HTTP %d", res.StatusCode)
	}
	var parsed scalewayQuery
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, false, fmt.Errorf("footprint: scaleway: %w", err)
	}
	if len(parsed.Projects) == 0 {
		return nil, false, nil
	}
	dayStr := start.Format(DayLayout)
	var rows []Row
	add := func(project, locality string, skus []scalewaySKU) {
		for _, k := range skus {
			if k.Impact == nil {
				continue
			}
			rows = append(rows, Row{
				Day: dayStr, Project: project, Locality: locality,
				SKU: k.SKU, Category: k.Category,
				KgCO2e: k.Impact.KgCO2e, M3Water: k.Impact.M3Water,
			})
		}
	}
	for _, p := range parsed.Projects {
		for _, r := range p.Regions {
			add(p.ProjectID, r.Region, r.SKUs)
			for _, z := range r.Zones {
				add(p.ProjectID, z.Zone, z.SKUs)
			}
		}
	}
	return rows, true, nil
}
