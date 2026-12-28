package source

// Chain prefers declarative connectors, then a registered fallback source.
type Chain struct {
	Primary     Source
	Declarative *Declarative
}

func Bind(primary Source, declarative *Declarative) Source {
	if declarative == nil {
		return primary
	}
	if primary == nil {
		return declarative
	}
	declarative.Fallback = primary
	return &Chain{Primary: primary, Declarative: declarative}
}

func (c *Chain) Lookup(caseID string, members []string, fact string) Lookup {
	return c.LookupRequest(Request{CaseID: caseID, Members: members, Fact: fact})
}

func (c *Chain) LookupRequest(req Request) Lookup {
	if c == nil {
		return unknownLookup(req.Fact, "unconfigured")
	}
	if c.Declarative != nil {
		if spec, ok := c.Declarative.Specs[req.Fact]; ok && spec.Connector() {
			return c.Declarative.LookupRequest(req)
		}
	}
	return lookupOrUnknown(c.Primary, req)
}
