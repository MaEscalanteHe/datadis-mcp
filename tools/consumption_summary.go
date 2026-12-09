package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getConsumptionSummaryInput struct {
	supply
	monthRange
	point
	Granularity granularity `json:"granularity" jsonschema:"\"day\" for one total per day, \"month\" for one total per month."`
	authorized
}

// RegisterGetConsumptionSummary adds get_consumption_summary.
func RegisterGetConsumptionSummary(server *mcp.Server, client *datadis.Client) {
	register(server, &mcp.Tool{
		Name: "get_consumption_summary",
		Description: "Returns daily or monthly totals of one supply's consumption for a range of months: consumed, surplus, generated and self-consumed kWh, " +
			"and how many hours had a consumption value. Prefer it to get_consumption_data when totals are enough: " +
			"a month of hourly values is about 720 rows, a month of daily totals is 31. " +
			"It asks Datadis the same query as get_consumption_data with measurementType \"0\", so both tools share one cached answer for the same range." +
			noteRangeLimits + noteDistributorError,
	}, func(ctx context.Context, in getConsumptionSummaryInput) (datadis.Response, error) {
		params, err := queryParams(in)
		if err != nil {
			return datadis.Response{}, err
		}
		params.Del("granularity")
		params.Set("measurementType", "0") // totals need nothing finer than hourly values
		resp, err := client.Get(ctx, "get-consumption-data-v2", params)
		if err != nil {
			return resp, err
		}
		resp.Body, err = summarize(resp.Body, in.Granularity)
		return resp, err
	})
}

// kwh holds the energy fields of a load curve row. A nil field means Datadis
// sent null, which stays null in a total until some row has a value.
type kwh struct {
	Consumption     *float64 `json:"consumptionKWh"`
	Surplus         *float64 `json:"surplusEnergyKWh"`
	Generation      *float64 `json:"generationEnergyKWh"`
	SelfConsumption *float64 `json:"selfConsumptionEnergyKWh"`
}

func (k *kwh) fields() []**float64 {
	return []**float64{&k.Consumption, &k.Surplus, &k.Generation, &k.SelfConsumption}
}

type total struct {
	Period string `json:"period"`
	Hours  int    `json:"hours"`
	kwh
}

// summarize adds up the rows of a get-consumption-data-v2 response by day
// (dates are YYYY/MM/DD) or by month, keeping Datadis's order.
func summarize(body []byte, g granularity) ([]byte, error) {
	var resp struct {
		TimeCurve []struct {
			Date string `json:"date"`
			Time string `json:"time"`
			kwh
		} `json:"timeCurve"`
		DistributorError json.RawMessage `json:"distributorError"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("reading the consumption from Datadis: %w", err)
	}
	totals := []*total{}
	byPeriod := map[string]*total{}
	for _, row := range resp.TimeCurve {
		// Hours run from 01:00 to 24:00. i-DE sometimes adds a 00:00 row to a
		// day that already has all 24 (reported by python-edata); counting it
		// would add an hour.
		if row.Time == "00:00" {
			continue
		}
		period := row.Date
		if g == "month" && len(period) >= len("YYYY/MM") {
			period = period[:len("YYYY/MM")]
		}
		t := byPeriod[period]
		if t == nil {
			t = &total{Period: period}
			byPeriod[period] = t
			totals = append(totals, t)
		}
		if row.Consumption != nil {
			t.Hours++
		}
		sums, values := t.fields(), row.fields()
		for i, v := range values {
			if *v == nil {
				continue
			}
			if *sums[i] == nil {
				*sums[i] = new(float64)
			}
			**sums[i] += **v
		}
	}
	for _, t := range totals {
		for _, sum := range t.fields() {
			if *sum != nil {
				**sum = math.Round(**sum*1000) / 1000 // Datadis reports watt-hours
			}
		}
	}
	return marshal(struct {
		Granularity      granularity     `json:"granularity"`
		Totals           []*total        `json:"totals"`
		DistributorError json.RawMessage `json:"distributorError,omitempty"`
	}{g, totals, resp.DistributorError})
}
