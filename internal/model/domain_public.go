package model

// Public returns a copy of the domain that is safe to send to a caller. It has
// no connector tokens or header values.
func (d Domain) Public() Domain {
	d.ActionTargets = append([]ActionTarget(nil), d.ActionTargets...)
	for i := range d.ActionTargets {
		d.ActionTargets[i].Token = ""
		d.ActionTargets[i].Headers = nil
	}
	d.MCP = append([]MCPServer(nil), d.MCP...)
	for i := range d.MCP {
		d.MCP[i].Headers = nil
	}
	return d
}
