package channels

import (
	channel "fkteams/internal/adapters/transport/channel"
	"fkteams/internal/adapters/transport/channel/discord"
	"fkteams/internal/adapters/transport/channel/qq"
	"fkteams/internal/adapters/transport/channel/weixin"
	"fkteams/internal/app/integration"
)

// RegisterDefaults 注册内置消息通道工厂。
func RegisterDefaults() *channel.FactoryRegistry {
	return RegisterWithLogin(nil)
}

// RegisterWithLogin 为本实例的微信通道绑定可选的网页登录状态。
func RegisterWithLogin(login *integration.LoginNotice) *channel.FactoryRegistry {
	registry := channel.NewFactoryRegistry()
	discord.Register(registry)
	qq.Register(registry)
	weixin.RegisterWithLogin(registry, login)
	return registry
}
