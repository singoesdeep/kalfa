package panel

// app.go is the port of src/panel/app.ts: the panel's whole route table.

// coreRoutes are the routes that belong to the panel itself rather than to a
// feature.
func coreRoutes(ctx *Context) []Route {
	return []Route{
		{
			Method: GET,
			Path:   "/api/ping",
			Handle: func(Request) (Response, error) {
				return JSON(200, pingBody{OK: true, Version: ctx.Version, Cwd: ctx.Cwd}), nil
			},
		},
	}
}

// pingBody is ping's answer, { ok, version, cwd } in that order.
type pingBody struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Cwd     string `json:"cwd"`
}

// BuildRoutes is the panel's whole route table. Each feature lives in its
// own module and is appended here by name, so the modules can grow
// independently.
func BuildRoutes(ctx *Context) []Route {
	var routes []Route
	routes = append(routes, coreRoutes(ctx)...)
	routes = append(routes, DataRoutes(ctx, DataDeps{})...)
	routes = append(routes, JobRoutes(ctx, JobDeps{})...)
	return routes
}
