package clientapp

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"

	"fmt"
	"github.com/timeflysoon/Open-Box/backend/internal/shareservers"
)

// App 分享配对路径(对齐上游 v0.1.511):
// GET/POST /client/v1/:routerId/share/:serverId/pair
// GET 返回 nonce(=当前代数 gen);POST 校验 proof 后返回封好的 {"gen","link"}。
// 节点链接由服务器档案现拼(shareservers.BuildShareLink),不再沿用面板交上来的链接。

func shareDeriveKey(pairCode, routerID, serverID string) ([]byte, error) {
	salt := []byte(fmt.Sprintf("openbox-share:%s:%s", routerID, serverID))
	return pbkdf2.Key(sha256.New, pairCode, salt, DefaultSealIter, sealKeyLen)
}

func shareProof(key []byte, nonce string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("openbox-pair-v1:" + nonce))
	return []byte(base64.RawURLEncoding.EncodeToString(m.Sum(nil)))
}

func (s *Service) sharePairingServer(ctx context.Context, routerID, serverID string) (map[string]any, error) {
	rid, err := s.RouterID(ctx)
	if err != nil {
		return nil, err
	}
	if routerID != rid {
		return nil, ErrSyncNotFound
	}
	servers, err := s.profileServers(ctx)
	if err != nil {
		return nil, err
	}
	srv := profileServerForPairing(servers, serverID)
	if srv == nil {
		return nil, ErrPairUnpaired
	}
	return srv, nil
}

// SharePairGet:GET pair → {nonce};nonce 就是当前代数 gen,首次访问会建配对码/代数。
func (s *Service) SharePairGet(ctx context.Context, routerID, serverID string) (nonce string, err error) {
	srv, err := s.sharePairingServer(ctx, routerID, serverID)
	if err != nil {
		return "", err
	}
	_, gen, err := s.ensureSharePairing(ctx, serverID, srv)
	if err != nil {
		return "", err
	}
	return gen, nil
}

// SharePairPost:POST pair {nonce,proof} → {sealed}(封着 {"gen":..,"link":..})。
func (s *Service) SharePairPost(ctx context.Context, routerID, serverID, nonce, proof string) (sealed string, err error) {
	return s.SharePairPostWithMeta(ctx, routerID, serverID, nonce, proof, DeviceMeta{})
}

func (s *Service) SharePairPostWithMeta(ctx context.Context, routerID, serverID, nonce, proof string, meta DeviceMeta) (sealed string, err error) {
	// 511 先认服务器(含路由器 ID),再看限速。
	srv, err := s.sharePairingServer(ctx, routerID, serverID)
	if err != nil {
		return "", err
	}
	now := s.now()
	if s.sharePairLimit == nil {
		s.sharePairLimit = &pairLimiter{}
	}
	if d := s.sharePairLimit.locked(now); d > 0 {
		return "", &PairLockedError{After: d}
	}
	code, gen, err := s.ensureSharePairing(ctx, serverID, srv)
	if err != nil {
		return "", err
	}
	if nonce != gen || !validGen(nonce) {
		return "", ErrPairExpired
	}
	key, err := shareDeriveKey(code, routerID, serverID)
	if err != nil {
		return "", err
	}
	want := pairProof(key, gen)
	got := []byte(proof)
	if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
		rem := s.sharePairLimit.fail(now)
		return "", &PairBadCodeError{Remaining: rem}
	}
	s.sharePairLimit.reset()
	link := shareservers.BuildShareLink(srv)
	if link == "" {
		return "", ErrPairUnpaired
	}
	if name, _ := srv["name"].(string); true {
		_ = s.recordShareDevice(context.Background(), serverID, name, meta)
	}
	// v0.1.523: 配对明文里带路由器当前全局圆角;客户端配对成功后立刻按它显示。
	plain, err := json.Marshal(map[string]any{"gen": gen, "link": link, "globalRadius": s.GlobalRadius()})
	if err != nil {
		return "", err
	}
	return sealBytes(key, plain, s.Rand)
}
