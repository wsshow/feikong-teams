package copilot

import (
	"context"
	"time"

	"fkteams/internal/app/config"
	"fkteams/internal/app/integration"
)

// NewDeviceLogin 为 Web 配置同一份 Copilot 凭据提供设备授权。
func NewDeviceLogin(gate *config.ExecutionGate) *integration.DeviceLogin {
	manager := GetTokenManager()
	return integration.NewDeviceLogin(func(ctx context.Context) (integration.DeviceChallenge, error) {
		code, err := RequestDeviceCode(ctx)
		if err != nil {
			return integration.DeviceChallenge{}, err
		}
		return integration.DeviceChallenge{UserCode: code.UserCode, Expires: time.Now().Add(time.Duration(code.ExpiresIn) * time.Second),
			Interval: time.Duration(max(5, code.Interval)) * time.Second,
			Poll: func(ctx context.Context) (func() error, bool, error) {
				githubToken, err := tryGetAccessToken(ctx, code.DeviceCode)
				switch err {
				case errPending:
					return nil, false, nil
				case errSlowDown:
					return nil, true, nil
				case nil:
				default:
					return nil, false, err
				}
				token, err := exchangeCopilotToken(ctx, githubToken)
				if err != nil {
					return nil, false, err
				}
				return func() error { return manager.SetToken(token) }, false, nil
			}}, nil
	}, manager.HasToken, func() error { return manager.SetToken(&Token{}) }, gate)
}
