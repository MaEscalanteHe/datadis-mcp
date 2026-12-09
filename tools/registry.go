// Package tools exposes the read-only Datadis endpoints as MCP tools. Each
// tool passes its arguments to Datadis as the query string and returns
// Datadis's JSON unchanged.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"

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
	RegisterGetMaxPower(server, client)
	RegisterGetReactiveData(server, client)
	RegisterGetGroups(server, client)
	RegisterListAuthorizations(server, client)
}

// yearMonth and measurementType carry their own schemas, so the SDK rejects a
// malformed value before it reaches Datadis, which rate-limits with 429.
type (
	yearMonth       string
	measurementType string
)

var schemaOptions = &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[yearMonth]():       {Type: "string", Pattern: `^\d{4}/(0[1-9]|1[0-2])$`},
	reflect.TypeFor[measurementType](): {Type: "string", Enum: []any{"0", "1"}},
}}

// Parameter groups shared by several tools. A field without omitempty is
// required.
type (
	authorized struct {
		AuthorizedNif string `json:"authorizedNif,omitempty" jsonschema:"NIF of a person who authorized this account to read their data. Leave it out for the account's own supplies."`
	}
	supply struct {
		Cups            string `json:"cups" jsonschema:"CUPS of the supply, as returned by get_supplies."`
		DistributorCode string `json:"distributorCode" jsonschema:"Distributor code of the supply, as returned by get_supplies."`
	}
	monthRange struct {
		StartDate yearMonth `json:"startDate" jsonschema:"Start month, as YYYY/MM."`
		EndDate   yearMonth `json:"endDate" jsonschema:"End month, as YYYY/MM."`
	}
)

// Notes for the agent that it cannot work out from the schema.
const (
	distributorCodes     = "Distributor codes: 1 Viesgo, 2 E-distribución, 3 E-redes, 4 ASEME, 5 UFD, 6 EOSA, 7 CIDE, 8 IDE."
	noteDistributorError = " A successful response may also list distributorError entries for distributors where the account has no supplies (such as code 15, \"Error interno distribuidora\"): they are informational and the call still worked."
	noteRangeLimits      = " Datadis rejects ranges that start more than two years ago. Some distributors fail a range that includes the first month of a contract: if a multi-month range errors or comes back empty, ask month by month. Datadis may answer 429 to a query repeated within 24 hours, so reuse earlier results instead of asking again."
)

// addTool registers a passthrough tool for endpoint, with In as its input.
func addTool[In any](server *mcp.Server, client *datadis.Client, tool *mcp.Tool, endpoint string) {
	schema, err := jsonschema.For[In](schemaOptions)
	if err != nil {
		panic(fmt.Sprintf("tool %s: %v", tool.Name, err)) // an input struct without a schema is a programming error
	}
	tool.InputSchema = schema
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		params, err := queryParams(in)
		if err != nil {
			return nil, nil, err
		}
		body, err := client.Get(ctx, endpoint, params)
		if err != nil {
			// The SDK turns the error into a result with IsError, so the agent
			// reads Datadis's status and message and can fix its arguments.
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil, nil
	})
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
