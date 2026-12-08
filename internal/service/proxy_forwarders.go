package service

import "clawbench/internal/portregistry"

// The forwarded-port registry lives in internal/portregistry (it owns no
// session state, only the port ledger). These aliases keep the service.Xxx
// names the handlers, SSH server and main already use.
type ProxyRegistry = portregistry.Registry

func NewProxyRegistry(selfPort int) *ProxyRegistry { return portregistry.NewProxyRegistry(selfPort) }

// ProxyService is the process-wide registry main.go installs at startup.
var ProxyService *ProxyRegistry

var (
	ErrRebindPortNotFound = portregistry.ErrRebindPortNotFound
	ErrRebindTargetTaken  = portregistry.ErrRebindTargetTaken
)
