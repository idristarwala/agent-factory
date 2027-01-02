// Package reach has one function per way of reaching a model call.
package reach

type model struct{}

func (model) Complete() {}

type host interface{ Ask() }

type realHost struct{}

func (realHost) Ask() { model{}.Complete() }

func each(fn func()) { fn() }

func Direct() { model{}.Complete() }

func ThroughInterface(h host) { h.Ask() }

func ThroughValue() { each(func() { realHost{}.Ask() }) }

func Clean() { each(func() {}) }
