# web/

Angular app (standalone components, signals, Vitest). Its build output goes to `../server/internal/webui/dist/web/` and is embedded into the Go binary.

## Commands

- `npm start`: dev server. It proxies `/api` and `/media` to `localhost:8096` (`proxy.conf.json`).
- `npm test -- --watch=false`: unit tests
- `npm run build`: production build into the server's embed directory
- `npm run gen:api`: regenerate `src/app/api/` from `../api/openapi/`. Normally `make proto` runs this.

## Conventions

- Talk to the server only through the generated services in `src/app/api/` (`SystemServiceService`, etc.). Don't hand-write `HttpClient` calls for the REST API.
- `src/app/api/` is generated, and a hook blocks edits to it. To change the API, change `proto/` and run `make proto`.
- `provideApi('')` is correct: API paths already start with `/api`, and the UI is served from the same origin.
- In the JSON, `int64` fields arrive as **strings**, field names are lowerCamelCase, and zero values are always present.
- Tests: use `provideHttpClientTesting()` and `HttpTestingController`, and assert on rendered DOM.
- Formatting: Prettier (`.prettierrc`). A hook runs it after edits.
