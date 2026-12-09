# datadis-mcp

An MCP server, written in Go, that gives an AI agent read access to the private API of [Datadis](https://datadis.es), the Spanish platform where electricity distributors publish consumption data. It is an unofficial project, not affiliated with Datadis.

Most tools are passthroughs: they take the same parameters as the Datadis endpoint and return Datadis's JSON, compacted. `get_consumption_summary` adds up the hourly load curve into daily or monthly totals, which turns a month of hourly values (about 134 KB) into about 4.5 KB of daily totals or 200 bytes for the month.

## Tools

| Tool | Datadis endpoint | Parameters (`?` = optional) |
|---|---|---|
| `get_supplies` | `get-supplies-v2` | `authorizedNif?`, `distributorCode?` |
| `get_distributors_with_supplies` | `get-distributors-with-supplies-v2` | `authorizedNif?` |
| `get_contract_detail` | `get-contract-detail-v2` | `cups`, `distributorCode`, `authorizedNif?` |
| `get_consumption_data` | `get-consumption-data-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `measurementType`, `pointType`, `firstDay?`, `lastDay?`, `authorizedNif?` |
| `get_consumption_summary` | `get-consumption-data-v2`, hourly | `cups`, `distributorCode`, `startDate`, `endDate`, `pointType`, `granularity` (`day` or `month`), `authorizedNif?` |
| `get_max_power` | `get-max-power-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `authorizedNif?` |
| `get_reactive_data` | `get-reactive-data-v2` | `cups`, `distributorCode`, `startDate`, `endDate`, `authorizedNif?` |

Dates are months in `YYYY/MM` form, and `measurementType` is `"0"` (hourly) or `"1"` (quarter-hourly). `firstDay` and `lastDay` (`YYYY/MM/DD`) are not sent to Datadis: the server uses them to return part of the curve, so an agent can read a month in pieces small enough for its client, all from one cached answer. Before calling Datadis, the server rejects malformed months, unknown distributor codes, point types and measurement types, and an empty CUPS. It leaves out the endpoints that create, cancel or delete data, and `get-groups-v2` and `list-authorization`, which answer 403 to personal accounts.

## Datadis limits

These come from calls to Datadis in December 2026:

- Repeating the exact same query within 24 hours gets a 429. A different date range counts as a new query.
- A range may not start more than two years back. Datadis's error message adds that it may not end after the current month or start after it ends.
- One month of hourly consumption is about 720 rows: 180 KB of JSON as Datadis sends it, 134 KB once this server compacts it.

The server keeps every successful answer in memory for 24 hours and serves a repeated query from there, with a note giving the time Datadis answered. The cache is lost on restart. While it lasts, a repeated query never reaches Datadis, `get_consumption_summary` and an hourly `get_consumption_data` share one query, and a call the client gave up on still fills the cache.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATADIS_USERNAME` | required | NIF of the Datadis account |
| `DATADIS_PASSWORD` | required | Password of the Datadis account |
| `MCP_ADDR` | `127.0.0.1:8080` | Listen address; only loopback IP addresses such as `127.0.0.1` or `[::1]` are accepted |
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

The server has no authentication yet, which is why it refuses to listen on anything but a loopback IP address: anyone who reaches the port could read the account's data.

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

The tests run against a fake Datadis and need no credentials.
