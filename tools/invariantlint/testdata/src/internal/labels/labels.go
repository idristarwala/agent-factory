package labels

const engineFallback = "go-fallback"

type Forecast struct {
	Engine, Model string
	Fallback      bool
}

func bad(f *Forecast, kind string) []any {
	f.Engine = "statsforecast" // want `reports a forecast as "statsforecast"`
	return []any{
		Forecast{Engine: "go", Model: "x", Fallback: true},                       // want `must set the engine to go-fallback` `must start with go-fallback`
		Forecast{Engine: engineFallback, Model: "LightGBM-" + kind},              // want `reports a forecast as "LightGBM-"`
		map[string]any{"engine": engineFallback, "model_name": "chronos-bolt"},   // want `reports a forecast as "chronos-bolt"`
		map[string]any{"fallback": true, "model": "go-fallback-" + kind, "x": 1}, // want `must set the engine to go-fallback`
	}
}

func good(f Forecast, kind string) []any {
	return []any{
		Forecast{Engine: engineFallback, Model: "go-fallback-" + kind, Fallback: true},
		map[string]any{"engine": f.Engine, "model": f.Model, "fallback": true},
		"the go-fallback model is not statsforecast",
	}
}
