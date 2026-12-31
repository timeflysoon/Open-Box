package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// ErrRoutingConflict 表示保存的 routing.expectedRevision 与当前档案不一致（530 的乐观并发保护）。
var ErrRoutingConflict = errors.New("routing conflict")

// RoutingRevision 返回 routing 对象的稳定摘要，供面板编辑时带上 expectedRevision。
func RoutingRevision(routing any) string {
	b, _ := json.Marshal(routing)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
