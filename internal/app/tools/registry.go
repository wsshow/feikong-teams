package tools

import (
	"context"
	"fkteams/internal/app/config"
	"fmt"
	"sync"

	runtimeport "fkteams/internal/ports/runtime"
	storageport "fkteams/internal/ports/storage"
	toolport "fkteams/internal/ports/tools"
	"fkteams/internal/runtime/resources"
)

type ToolResolveContext struct {
	AgentID       string
	WorkspaceDir  string
	SessionsDir   string
	RuntimeDir    string
	Cleaner       *resources.Cleaner
	Config        *config.Config
	SSH           *SSHConfig
	HistoryReader storageport.SessionMessageReader
}

// SSHConfig 复用智能体连接配置。
type SSHConfig = config.AgentSSH

type resolveContextPatchKey struct{}

type ToolGroupFactory func(ctx ToolResolveContext) ([]runtimeport.Tool, error)

type ToolGroupRegistration struct {
	Info    ToolGroupInfo
	Factory ToolGroupFactory
}

type ToolGroupRegistry struct {
	mu          sync.RWMutex
	order       []string
	groups      map[string]toolGroupEntry
	frozen      bool
	mcpProvider toolport.MCPProvider
	resolveCtx  ToolResolveContext
}

type toolGroupEntry struct {
	info    ToolGroupInfo
	factory ToolGroupFactory
}

type registryContextKey struct{}

func WithResolveContextPatch(ctx context.Context, patch ToolResolveContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := resolveContextPatchFromContext(ctx); ok {
		patch = mergeResolveContext(existing, patch)
	}
	return context.WithValue(ctx, resolveContextPatchKey{}, patch)
}

func resolveContextPatchFromContext(ctx context.Context) (ToolResolveContext, bool) {
	if ctx == nil {
		return ToolResolveContext{}, false
	}
	patch, ok := ctx.Value(resolveContextPatchKey{}).(ToolResolveContext)
	return patch, ok
}

func NewToolGroupRegistry(resolveContext ...ToolResolveContext) *ToolGroupRegistry {
	var ctx ToolResolveContext
	if len(resolveContext) > 0 {
		ctx = resolveContext[0]
	}
	return &ToolGroupRegistry{groups: make(map[string]toolGroupEntry), resolveCtx: ctx}
}

func WithRegistry(ctx context.Context, registry *ToolGroupRegistry) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if registry == nil {
		return ctx
	}
	return context.WithValue(ctx, registryContextKey{}, registry)
}

func RegistryFromContext(ctx context.Context) (*ToolGroupRegistry, bool) {
	if ctx == nil {
		return nil, false
	}
	registry, ok := ctx.Value(registryContextKey{}).(*ToolGroupRegistry)
	return registry, ok && registry != nil
}

func RequireRegistry(ctx context.Context) (*ToolGroupRegistry, error) {
	if registry, ok := RegistryFromContext(ctx); ok {
		return registry, nil
	}
	return nil, fmt.Errorf("tool registry is not configured")
}

func (r *ToolGroupRegistry) Register(reg ToolGroupRegistration) error {
	if r == nil {
		return fmt.Errorf("tool group registry is nil")
	}
	info := cloneToolGroupInfo(reg.Info)
	if info.Name == "" {
		return fmt.Errorf("tool group name is empty")
	}
	if reg.Factory == nil {
		return fmt.Errorf("tool group %s factory is nil", info.Name)
	}
	if info.DisplayName == "" {
		return fmt.Errorf("tool group %s display name is empty", info.Name)
	}
	if info.Description == "" {
		return fmt.Errorf("tool group %s description is empty", info.Name)
	}
	if info.Category == "" {
		return fmt.Errorf("tool group %s category is empty", info.Name)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return fmt.Errorf("tool group registry is frozen")
	}
	if _, exists := r.groups[info.Name]; exists {
		return fmt.Errorf("tool group %s already registered", info.Name)
	}
	r.groups[info.Name] = toolGroupEntry{info: info, factory: reg.Factory}
	r.order = append(r.order, info.Name)
	return nil
}

func (c ToolResolveContext) groupName(name string) string {
	if name == "ssh" && (c.SSH == nil || *c.SSH == (SSHConfig{})) {
		return "remote"
	}
	return name
}

// EffectiveGroupNames 合并指向同一共享连接工具组的声明，并保留显式配置的旧 SSH 工具。
func EffectiveGroupNames(ctx context.Context, names []string) []string {
	registry, _ := RegistryFromContext(ctx)
	resolve := registry.ResolveContextFor(ctx, nil)
	seen := make(map[string]bool, len(names))
	result := make([]string, 0, len(names))
	for _, name := range names {
		name = resolve.groupName(name)
		if name != "" && !seen[name] {
			result = append(result, name)
			seen[name] = true
		}
	}
	return result
}

func (r *ToolGroupRegistry) Resolve(ctx context.Context, name string, cleaner *resources.Cleaner) ([]runtimeport.Tool, bool, error) {
	if r == nil {
		return nil, false, fmt.Errorf("tool group registry is nil")
	}
	resolveCtx := r.ResolveContextFor(ctx, cleaner)
	r.mu.RLock()
	entry, ok := r.groups[resolveCtx.groupName(name)]
	r.mu.RUnlock()
	if !ok {
		return nil, false, nil
	}
	tools, err := entry.factory(resolveCtx)
	if err != nil {
		return nil, true, err
	}
	return tools, true, nil
}

func (r *ToolGroupRegistry) ResolveContext(cleaner *resources.Cleaner) ToolResolveContext {
	return r.ResolveContextFor(context.Background(), cleaner)
}

func (r *ToolGroupRegistry) ResolveContextFor(ctx context.Context, cleaner *resources.Cleaner) ToolResolveContext {
	if r == nil {
		return ToolResolveContext{Cleaner: cleaner}
	}
	r.mu.RLock()
	resolveCtx := r.resolveCtx
	if resolveCtx.Config == nil {
		resolveCtx.Config = config.Get()
	}
	r.mu.RUnlock()
	if cleaner != nil {
		resolveCtx.Cleaner = cleaner
	}
	if patch, ok := resolveContextPatchFromContext(ctx); ok {
		resolveCtx = mergeResolveContext(resolveCtx, patch)
	}
	return resolveCtx
}

func mergeResolveContext(base, patch ToolResolveContext) ToolResolveContext {
	if patch.AgentID != "" {
		base.AgentID = patch.AgentID
	}
	if patch.WorkspaceDir != "" {
		base.WorkspaceDir = patch.WorkspaceDir
	}
	if patch.SessionsDir != "" {
		base.SessionsDir = patch.SessionsDir
	}
	if patch.RuntimeDir != "" {
		base.RuntimeDir = patch.RuntimeDir
	}
	if patch.Cleaner != nil {
		base.Cleaner = patch.Cleaner
	}
	if patch.Config != nil {
		base.Config = patch.Config
	}
	if patch.SSH != nil {
		base.SSH = patch.SSH
	}
	if patch.HistoryReader != nil {
		base.HistoryReader = patch.HistoryReader
	}
	return base
}

func (r *ToolGroupRegistry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.order))
	for _, name := range r.order {
		entry, ok := r.groups[name]
		if !ok || entry.info.Hidden {
			continue
		}
		names = append(names, name)
	}
	return names
}

func (r *ToolGroupRegistry) Infos() []ToolGroupInfo {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	infos := make([]ToolGroupInfo, 0, len(r.order))
	for _, name := range r.order {
		entry, ok := r.groups[name]
		if !ok || entry.info.Hidden {
			continue
		}
		infos = append(infos, cloneToolGroupInfo(entry.info))
	}
	return infos
}

func (r *ToolGroupRegistry) Freeze() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frozen = true
}
