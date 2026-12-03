package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"fkteams/internal/runtime/resources"
)

// ErrVersionConflict 表示文本自读取后发生了变化。
var ErrVersionConflict = errors.New("file changed before saving")

// ErrInvalidVersion 表示客户端传入的内容版本格式无效。
var ErrInvalidVersion = errors.New("invalid expected file version")

// TextVersion 返回文本原始字节的内容版本。
func TextVersion(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TextEditor 在同一工作空间内串行化编辑提交，兼容文件路径别名。
type TextEditor struct {
	locks resources.KeyedLocks
}

// Save 将版本比较和写入放在同一租约内。旧客户端省略版本时沿用直接保存。
func (e *TextEditor) Save(ctx context.Context, scope string, expected *string, inspect func(readContent bool) ([]byte, error), publish func() error) error {
	if expected != nil {
		raw, err := hex.DecodeString(*expected)
		if err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != *expected {
			return ErrInvalidVersion
		}
	}
	release, err := e.locks.Acquire(ctx, scope)
	if err != nil {
		return err
	}
	defer release()
	current, err := inspect(expected != nil)
	if err != nil {
		return err
	}
	if expected != nil && TextVersion(current) != *expected {
		return ErrVersionConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish()
}
