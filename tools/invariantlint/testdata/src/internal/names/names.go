package names

type productGrouping struct{} // want `"product-grouping" is the name of a domain`

func bad(id string) bool {
	return id == "support-requests" // want `"support-requests" is the name of a domain`
}

func good(id string) bool { return id == "requests" }
