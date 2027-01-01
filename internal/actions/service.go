package actions

// Service runs preview, authorization, execute, settle, and delivery readback.
// Host stays on each Service so a tenant copy uses that tenant's store.
type Service struct {
	Host Host
}

// New returns an actions service bound to host.
func New(host Host) *Service {
	return &Service{Host: host}
}
