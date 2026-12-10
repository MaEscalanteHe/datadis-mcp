# datadis-mcp

An MCP server, written in Go, that gives an AI agent read access to the private API of [Datadis](https://datadis.es), the Spanish platform where electricity distributors publish consumption data. It is an unofficial project, not affiliated with Datadis.

Most tools are passthroughs: they take the same parameters as the Datadis endpoint and return Datadis's JSON, compacted. `get_consumption_summary` adds up the hourly load curve into daily or monthly totals, which turns a month of hourly values (about 134 KB) into about 4.5 KB of daily totals or 200 bytes for the month.

## Requirements

- Go 1.27.5 or later, to build from source.
- A Datadis account. The server logs in with the same NIF and password as the website, and a personal account is enough: the API does not need the partner role.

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

Dates are months in `YYYY/MM` form, and `measurementType` is `"0"` (hourly) or `"1"` (quarter-hourly). `authorizedNif` reads the supplies of someone who authorized the account in Datadis; without it, the tools read the account's own. `firstDay` and `lastDay` (`YYYY/MM/DD`) are not sent to Datadis: the server uses them to return part of the curve, so an agent can read a month in pieces small enough for its client, all from one cached answer.

Before calling Datadis, the server rejects malformed months and days, unknown distributor codes, point types and measurement types, an empty CUPS, and a day filter that falls outside the queried months or has `firstDay` after `lastDay`.

The server only exposes the read endpoints in the table. It leaves out the ones that change the account, such as `new-authorization` and `cancel-authorization`, which are GET requests too, and `get-groups-v2` and `list-authorization`, which answer 403 to personal accounts.

## Datadis limits

Datadis does not document these limits, so they may change without notice:

- Repeating the exact same query within 24 hours gets a 429. A different date range counts as a new query.
- A range may not start more than two years back. Datadis's error message adds that it may not end after the current month or start after it ends.
- One month of hourly consumption is about 720 rows: 180 KB of JSON as Datadis sends it, 134 KB once this server compacts it.

The server keeps every successful answer in memory for 24 hours and serves a repeated query from there, with a note giving the time Datadis answered. The cache is lost on restart. Until then, a repeated query never reaches Datadis, `get_consumption_summary` and an hourly `get_consumption_data` share one query, and a call the client gave up on still fills the cache.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATADIS_USERNAME` | required | NIF of the Datadis account |
| `DATADIS_PASSWORD` | required | Password of the Datadis account |
| `MCP_ADDR` | `127.0.0.1:8080` | Listen address. Without OAuth it must be a loopback IP address such as `127.0.0.1` or `[::1]` (see below) |
| `MCP_PUBLIC_URL` | none | With OAuth, the https origin clients reach the server at, such as `https://mcp.example.com`, with no port or path |
| `MCP_OWNER_PASSWORD` | none | With OAuth, the password the sign-in form asks for, at least 20 characters |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

Setting both `MCP_PUBLIC_URL` and `MCP_OWNER_PASSWORD` turns OAuth on; setting only one is an error.

Logs record the method, path, status and duration of each Datadis request, and the method, path, `Host`, status and duration of each request the server answers. With OAuth, they also record the URL of each Client ID Metadata Document the server fetches. They never include query strings (NIFs, CUPS, authorization codes), passwords or tokens.

## Running

### Open, on loopback

Without the OAuth variables the server has no authentication, so it refuses to listen on anything but a loopback IP address: anyone who reaches the port could read the account's data. Host names such as `localhost` are refused too, because they can resolve to another address.

```sh
export DATADIS_USERNAME=... DATADIS_PASSWORD=...
go run .
```

The server answers at `http://127.0.0.1:8080/mcp`. To use it from Claude Code:

```sh
claude mcp add --transport http datadis http://127.0.0.1:8080/mcp
```

### Behind OAuth

With `MCP_PUBLIC_URL` and `MCP_OWNER_PASSWORD`, `/mcp` needs an access token from the OAuth 2.1 authorization server built into the binary, and `MCP_ADDR` may be any address. It is meant for one owner who connects from claude.ai and Claude Code:

- Clients identify themselves with a Client ID Metadata Document, and only documents hosted on `claude.ai` are accepted. There is no dynamic client registration.
- Signing in shows a form that asks for `MCP_OWNER_PASSWORD`. It answers every attempt without locking out, which is why the password needs at least 20 characters.
- Tokens live in memory, so after a restart every client has to connect again. Access tokens last an hour, and refresh tokens 30 days from the last refresh.
- `/mcp` only answers requests whose `Host` is the public host or a loopback one.

The server speaks plain HTTP: a reverse proxy in front of it has to serve `MCP_PUBLIC_URL` over TLS. Any WAF or bot protection in front has to let Anthropic's servers reach `/mcp`, `/token` and `/.well-known/`, or claude.ai cannot connect.

In claude.ai, add `<MCP_PUBLIC_URL>/mcp` as a custom connector with Claude's OAuth client. In Claude Code:

```sh
claude mcp add --transport http datadis https://mcp.example.com/mcp
```

### Container image

Each release publishes the image for linux/amd64 and linux/arm64 to `ghcr.io/maescalantehe/datadis-mcp`, tagged `X.Y.Z`, `X.Y` and `latest`:

```sh
docker run -p 8080:8080 --env-file datadis-mcp.env ghcr.io/maescalantehe/datadis-mcp:latest
```

To build the image from source instead:

```sh
docker build -t datadis-mcp .
docker run -p 8080:8080 --env-file datadis-mcp.env datadis-mcp
```

`datadis-mcp.env` holds the variables of the configuration table. The image sets `MCP_ADDR=0.0.0.0:8080`, so it only starts with OAuth configured. The binary is static, and runs the same outside a container, for example in an LXC.

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

The tests run against a fake Datadis and need no credentials. CI runs the same commands and builds the image for both platforms on every pull request and push to `main`, and again every Monday to catch newly published vulnerabilities.

A GitHub release with a `vX.Y.Z` tag on `main` publishes the image, with the tag as the server version:

```sh
gh release create vX.Y.Z --target main --generate-notes
```

Binaries built any other way report version `dev`.

## License

[MIT](LICENSE)
