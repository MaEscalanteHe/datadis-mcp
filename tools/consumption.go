package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getConsumptionDataInput struct {
	supply
	monthRange
	MeasurementType measurementType `json:"measurementType" jsonschema:"\"0\" for hourly values, \"1\" for quarter-hourly values."`
	point
	FirstDay day `json:"firstDay,omitempty" jsonschema:"Optional first day to return, as YYYY/MM/DD. Rows before it are left out."`
	LastDay  day `json:"lastDay,omitempty" jsonschema:"Optional last day to return, included, as YYYY/MM/DD. Rows after it are left out."`
	authorized
}

// RegisterGetConsumptionData adds get_consumption_data.
func RegisterGetConsumptionData(server *mcp.Server, client *datadis.Client) {
	register(server, &mcp.Tool{
		Name: "get_consumption_data",
		Description: "Returns the load curve of one supply for a range of months: consumed kWh per hour or per quarter hour, " +
			"whether each value is real or estimated, and the surplus, generation and self-consumption kWh. " +
			"Datadis documents quarter-hourly values only for pointType 1 and 2, and also 3 with E-distribución (distributorCode 2); asked for them, a pointType 5 supply returned an empty curve. " +
			"As returned here, hourly values take about 4.5 KB a day (134 KB a month) and quarter-hourly ones about 18 KB a day, which can exceed what the client accepts. " +
			"To read a long curve in parts, repeat the call with firstDay and lastDay, about two weeks at a time for hourly values or four days for quarter-hourly ones: " +
			"the server filters its cached answer without asking Datadis again. " +
			"For daily or monthly totals use get_consumption_summary instead." +
			noteRangeLimits + noteDistributorError,
	}, func(ctx context.Context, in getConsumptionDataInput) (datadis.Response, error) {
		if err := checkDays(in.FirstDay, in.LastDay, in.StartDate, in.EndDate); err != nil {
			return datadis.Response{}, err
		}
		params, err := queryParams(in)
		if err != nil {
			return datadis.Response{}, err
		}
		// The day filter is this server's, not Datadis's: the query stays the
		// same, so every part comes from one cached answer.
		params.Del("firstDay")
		params.Del("lastDay")
		resp, err := client.Get(ctx, "get-consumption-data-v2", params)
		if err != nil {
			return resp, err
		}
		resp.Body, err = filterDays(resp.Body, in.FirstDay, in.LastDay)
		return resp, err
	})
}

// checkDays refuses a day filter that could only give an empty curve, which
// the agent would take for missing data.
func checkDays(first, last day, start, end yearMonth) error {
	if first != "" && last != "" && first > last {
		return fmt.Errorf("firstDay %s is after lastDay %s", first, last)
	}
	for _, d := range []day{first, last} {
		if month := yearMonth(d[:min(len(d), len("YYYY/MM"))]); d != "" && (month < start || month > end) {
			return fmt.Errorf("day %s is outside the queried months %s to %s", d, start, end)
		}
	}
	return nil
}

// filterDays keeps the timeCurve rows dated from first to last, both included
// and either optional, and returns the body compacted. Datadis writes dates as
// zero-padded YYYY/MM/DD, so comparing the strings compares the days.
func filterDays(body []byte, first, last day) ([]byte, error) {
	if first == "" && last == "" {
		return compactJSON(body), nil
	}
	var resp map[string]json.RawMessage
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("reading the consumption from Datadis: %w", err)
	}
	raw, ok := resp["timeCurve"]
	if !ok {
		return compactJSON(body), nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("reading the consumption from Datadis: %w", err)
	}
	kept := []json.RawMessage{}
	for _, row := range rows {
		var r struct {
			Date day `json:"date"`
		}
		if err := json.Unmarshal(row, &r); err != nil {
			return nil, fmt.Errorf("reading the consumption from Datadis: %w", err)
		}
		if (first == "" || r.Date >= first) && (last == "" || r.Date <= last) {
			kept = append(kept, row)
		}
	}
	var err error
	if resp["timeCurve"], err = marshal(kept); err != nil {
		return nil, err
	}
	return marshal(resp)
}
