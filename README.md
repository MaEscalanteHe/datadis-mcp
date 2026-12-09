# datadis-mcp

An MCP server, written in Go, that gives an AI agent read access to the private API of [Datadis](https://datadis.es), the Spanish platform where electricity distributors publish consumption data. It is an unofficial project, not affiliated with Datadis.

Every tool is a passthrough: it takes the same parameters as the Datadis endpoint and returns Datadis's JSON unchanged.

## Tools

| Tool | Datadis endpoint | Parameters (`?` = optional) |
|---|---|---|
| `get_supplies` | `get-supplies-v2` | `authorizedNif?`, `distributorCode?` |
| `get_distributors_with_supplies` | `get-distributors-with-supplies-v2` | `authorizedNif?` |
| `get_contract_detail` | `get-contract-detail-v2` | `cups`, `distributorCode`, `authorizedNif?` |
| `get_consumption_data` | `get-consumption-data-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `measurementType`, `pointType`, `authorizedNif?` |
| `get_max_power` | `get-max-power-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `authorizedNif?` |
| `get_reactive_data` | `get-reactive-data-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `authorizedNif?` |
| `get_groups` | `get-groups-v2` | none |
| `list_authorizations` | `list-authorization` | `ownerNif?` |

Dates are months in `YYYY/MM` form, and `measurementType` is `"0"` (hourly) or `"1"` (quarter-hourly). The server rejects malformed arguments before they reach Datadis, and leaves out the endpoints that create, cancel or delete data.

## Datadis limits

These were checked against Datadis in December 2026:

- Repeating the exact same query within 24 hours gets a 429. A different date range counts as a new query.
- A range may not start more than two years back, end after the current month, or start after it ends.
- One month of hourly consumption is about 720 rows and 180 KB of JSON.
- A personal account gets 403 from `get_groups` and `list_authorizations`.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATADIS_USERNAME` | required | NIF of the Datadis account |
| `DATADIS_PASSWORD` | required | Password of the Datadis account |
| `MCP_ADDR` | `127.0.0.1:8080` | Listen address; only loopback addresses are accepted |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

Logs record the method, path, status and duration of each Datadis request. They never include the query string (NIFs and CUPS), the password or the token.

## Running

```sh
export DATADIS_USERNAME=... DATADIS_PASSWORD=...
go run .
```

The server answers at `http://127.0.0.1:8080/mcp`. To use it from Claude Code:

```sh
claude mcp add --transport http datadis http://127.0.0.1:8080/mcp
```

The server has no authentication yet, which is why it refuses to listen on anything but a loopback address: anyone who reaches the port could read the account's data.

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

The tests run against a fake Datadis and need no credentials.
