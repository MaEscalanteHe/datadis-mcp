// Package tools exposes the read-only Datadis endpoints as MCP tools. Most
// tools pass their arguments to Datadis as the query string and return
// Datadis's JSON, compacted.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/maescalantehe/datadis-mcp/datadis"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RegisterTools adds every Datadis tool to server.
func RegisterTools(server *mcp.Server, client *datadis.Client) {
	RegisterGetSupplies(server, client)
	RegisterGetDistributorsWithSupplies(server, client)
	RegisterGetContractDetail(server, client)
	RegisterGetConsumptionData(server, client)
	RegisterGetConsumptionSummary(server, client)
	RegisterGetMaxPower(server, client)
	RegisterGetReactiveData(server, client)
}

// These types carry their own schemas, so the SDK rejects a malformed value
// before it reaches Datadis, which rate-limits with 429. The codes are the
// ones Datadis documents.
type (
	yearMonth       string
	measurementType string
	granularity     string
	distributorCode string
	pointType       string
	cupsCode        string
	day             string
)

var schemaOptions = &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[yearMonth]():       {Type: "string", Pattern: `^\d{4}/(0[1-9]|1[0-2])$`},
	reflect.TypeFor[measurementType](): {Type: "string", Enum: []any{"0", "1"}},
	reflect.TypeFor[granularity]():     {Type: "string", Enum: []any{"day", "month"}},
	reflect.TypeFor[distributorCode](): {Type: "string", Enum: []any{"1", "2", "3", "4", "5", "6", "7", "8"}},
	reflect.TypeFor[pointType]():       {Type: "string", Enum: []any{"1", "2", "3", "4", "5"}},
	reflect.TypeFor[cupsCode]():        {Type: "string", MinLength: jsonschema.Ptr(1)},
	reflect.TypeFor[day]():             {Type: "string", Pattern: `^\d{4}/(0[1-9]|1[0-2])/(0[1-9]|[12]\d|3[01])$`},
}}

// Parameter groups shared by several tools. A field without omitempty is
// required.
type (
	authorized struct {
		AuthorizedNif string `json:"authorizedNif,omitempty" jsonschema:"NIF of a person who authorized this account to read their data. Leave it out for the account's own supplies."`
	}
	supply struct {
		Cups            cupsCode        `json:"cups" jsonschema:"CUPS of the supply, as returned by get_supplies."`
		DistributorCode distributorCode `json:"distributorCode" jsonschema:"Distributor code of the supply, as returned by get_supplies."`
	}
	monthRange struct {
		StartDate yearMonth `json:"startDate" jsonschema:"Start month, as YYYY/MM."`
		EndDate   yearMonth `json:"endDate" jsonschema:"End month, included, as YYYY/MM. Use the same month as startDate for a single month."`
	}
	point struct {
		PointType pointType `json:"pointType" jsonschema:"Point type of the supply (1 to 5) as a string, such as \"5\"; get_supplies returns it as a number."`
	}
)

// Notes for the agent that it cannot work out from the schema. Behaviour
// seen in calls to Datadis on 2026-12-09, with three exceptions: the date
// rules other than the two-year limit come from the text of Datadis's 400
// answer, the point types with quarter-hourly values come from its
// documentation, and the failure on a contract's first month comes from
// python-edata.
const (
	distributorCodes     = "Distributor codes: 1 Viesgo, 2 E-distribución, 3 E-redes, 4 ASEME, 5 UFD, 6 EOSA, 7 CIDE, 8 IDE."
	noteDistributorError = " A 200 response may also carry distributorError entries. For distributors where the account has no supplies they can be ignored: code 15 or 10 (\"Error interno distribuidora\") or code 2 (the distributor cannot give data for that NIF). An entry for the supply's own distributor next to empty data means that distributor returned nothing for the request."
	noteRangeLimits      = " Datadis answers 400 when a month is after the current one, when startDate is after endDate, or when startDate is more than two years back: the earliest accepted month is the first one that starts within the last two years." +
		" Datadis answers 429 (\"Consulta ya realizada en las últimas 24 horas\") to the exact same query repeated within 24 hours; a different range is a different query and goes through. This server keeps every successful answer for 24 hours and serves a repeated query from that cache, marked with the time Datadis gave it; a repeat still gets 429 after a server restart, or when another client asked first." +
		" Some distributors fail a range that includes the first month of a contract: if a multi-month range fails or comes back empty, ask month by month."
)

// addTool registers a passthrough tool for endpoint, with In as its input.
func addTool[In any](server *mcp.Server, client *datadis.Client, tool *mcp.Tool, endpoint string) {
	register(server, tool, func(ctx context.Context, in In) (datadis.Response, error) {
		params, err := queryParams(in)
		if err != nil {
			return datadis.Response{}, err
		}
		resp, err := client.Get(ctx, endpoint, params)
		resp.Body = compactJSON(resp.Body)
		return resp, err
	})
}

// marshal is json.Marshal without HTML escaping, so the text keeps &, < and >
// as Datadis sent them.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// compactJSON drops the indentation Datadis adds, about a quarter of the
// agent's tokens. It writes a copy, since cached bodies are shared, and returns
// body as it is when it is not JSON.
func compactJSON(body []byte) []byte {
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil {
		return body
	}
	return compact.Bytes()
}

// register adds a tool whose input schema comes from In and whose result is
// the body run returns, followed by a note when that body comes from the
// cache.
func register[In any](server *mcp.Server, tool *mcp.Tool, run func(context.Context, In) (datadis.Response, error)) {
	schema, err := jsonschema.For[In](schemaOptions)
	if err != nil {
		panic(fmt.Sprintf("tool %s: %v", tool.Name, err)) // an input struct without a schema is a programming error
	}
	tool.InputSchema = schema
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		resp, err := run(ctx, in)
		if err != nil {
			// The SDK turns the error into a result with IsError, so the agent
			// reads Datadis's status and message and can fix its arguments.
			return nil, nil, err
		}
		content := []mcp.Content{&mcp.TextContent{Text: string(resp.Body)}}
		if !resp.CachedAt.IsZero() {
			content = append(content, &mcp.TextContent{Text: cacheNote(resp.CachedAt)})
		}
		return &mcp.CallToolResult{Content: content}, nil, nil
	})
}

// cacheNote tells the agent how old a cached answer is, which matters for the
// current month: its data keeps growing after the answer.
func cacheNote(at time.Time) string {
	return "This answer comes from the server's cache: Datadis gave it at " + at.Format(time.RFC3339) +
		" and refuses to repeat the same query within 24 hours."
}

// queryParams turns an input struct into query parameters named after its
// json tags. Every field is a string, and omitempty drops the unset ones.
func queryParams(in any) (url.Values, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var fields map[string]string
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	params := url.Values{}
	for k, v := range fields {
		params.Set(k, v)
	}
	return params, nil
}
