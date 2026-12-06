package bridge

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"
)

const oauthStateFileName = "oauth-state.json"
const maxOAuthStateBytes = 2 * 1024 * 1024
const maxOAuthTokens = 512

type oauthDiskState struct {
	Clients map[string]oauthClient `json:"clients"`
	Access  map[string]authToken   `json:"access"`
	Refresh map[string]authToken   `json:"refresh"`
}

type oauthEnvelope struct {
	Version    int    `json:"version"`
	Binding    string `json:"binding"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// Binding to both credentials and issuer prevents old sessions from returning
// after an offline credential rotation or public URL change, even if a later
// revocation save fails. No encryption key is stored in the session file.
func (o *OAuth) currentStorageIdentity() ([32]byte, string) {
	s := o.store.Secrets()
	key := sha256.Sum256([]byte("WebGeminiCoding OAuth storage key v1\x00" + s.Owner + "\x00" + s.Bearer + "\x00" + s.ClientSecret + "\x00" + s.OAuthEpoch))
	binding := digest("WebGeminiCoding OAuth binding v1\x00" + string(key[:]) + "\x00" + s.ClientID + "\x00" + o.store.Config().PublicURL)
	return key, binding
}

func (o *OAuth) syncStorageIdentityLocked() {
	key, binding := o.currentStorageIdentity()
	if binding == o.storageBinding {
		return
	}
	o.storageKey, o.storageBinding = key, binding
	clear(o.access)
	clear(o.refresh)
	clear(o.codes)
	clear(o.flows)
	clear(o.returns)
	o.storageBlocked, o.storageError = false, ""
}

func (o *OAuth) stateLocked() oauthDiskState {
	return oauthDiskState{maps.Clone(o.clients), maps.Clone(o.access), maps.Clone(o.refresh)}
}

func (o *OAuth) restoreStateLocked(state oauthDiskState) {
	o.clients, o.access, o.refresh = state.Clients, state.Access, state.Refresh
}

func (o *OAuth) storageCipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(o.storageKey[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (o *OAuth) storageReadFailure() {
	clear(o.clients)
	clear(o.access)
	clear(o.refresh)
	o.storageBlocked = true
	o.storageError = "认证记录读取失败，原 oauth-state.json 已保留。请检查该文件，或在连接设置中重新生成密钥后重新授权。"
}

// Loading is read-only: an extra process that cannot bind the service ports
// must never replace a running instance's authorization state.
func (o *OAuth) loadState() {
	o.mu.Lock()
	defer o.mu.Unlock()
	path := filepath.Join(o.store.Dir, oauthStateFileName)
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxOAuthStateBytes {
		o.storageReadFailure()
		return
	}
	f, err := os.Open(path)
	if err != nil {
		o.storageReadFailure()
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxOAuthStateBytes+1))
	var envelope oauthEnvelope
	if err != nil || len(b) > maxOAuthStateBytes || json.Unmarshal(b, &envelope) != nil || envelope.Version != 1 || !challengePattern.MatchString(envelope.Binding) {
		o.storageReadFailure()
		return
	}
	if envelope.Binding != o.storageBinding {
		// The owner changed the issuer or credentials; old sessions stay invalid.
		o.storageError = "连接地址或连接凭据已变化，旧认证记录未载入；请重新连接并完成授权。"
		return
	}
	aead, err := o.storageCipher()
	if err != nil || len(envelope.Nonce) != aead.NonceSize() {
		o.storageReadFailure()
		return
	}
	plain, err := aead.Open(nil, envelope.Nonce, envelope.Ciphertext, []byte(envelope.Binding))
	var state oauthDiskState
	if err != nil || json.Unmarshal(plain, &state) != nil || state.Clients == nil || state.Access == nil || state.Refresh == nil || len(state.Clients) > 64 || len(state.Access) > maxOAuthTokens || len(state.Refresh) > maxOAuthTokens {
		o.storageReadFailure()
		return
	}
	for id, client := range state.Clients {
		if id != client.ID || !challengePattern.MatchString(id) || len(client.Redirects) == 0 || len(client.Redirects) > 10 || (client.Method != "none" && client.Method != "client_secret_post" && client.Method != "client_secret_basic") || (client.Method == "none" && client.Secret != "") || (client.Method != "none" && len(client.Secret) < 32) {
			o.storageReadFailure()
			return
		}
		allowed := true
		for _, redirect := range client.Redirects {
			allowed = allowed && o.allowedRedirect(redirect)
		}
		if allowed {
			o.clients[id] = client
		}
	}
	now := time.Now()
	staticID := o.store.Secrets().ClientID
	for _, tokens := range []struct{ src, dst map[string]authToken }{{state.Access, o.access}, {state.Refresh, o.refresh}} {
		for hash, token := range tokens.src {
			if !challengePattern.MatchString(hash) || !challengePattern.MatchString(token.Family) {
				o.storageReadFailure()
				return
			}
			_, dynamic := o.clients[token.Client]
			if now.Before(token.Expires) && (token.Client == staticID || dynamic) {
				tokens.dst[hash] = token
			}
		}
	}
}

// Caller holds mu. A response containing new credentials is sent only after
// their encrypted snapshot has been atomically saved and fsynced.
func (o *OAuth) persistStateLocked() error {
	if o.storageBlocked {
		return errors.New("认证记录不可用")
	}
	fail := func(err error) error {
		o.storageError = "认证记录保存失败，请检查配置目录权限或磁盘空间。新授权、续期或撤销未完成，请修复后重试。"
		return err
	}
	plain, err := json.Marshal(oauthDiskState{o.clients, o.access, o.refresh})
	if err != nil {
		return fail(err)
	}
	aead, err := o.storageCipher()
	if err != nil {
		return fail(err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return fail(err)
	}
	envelope := oauthEnvelope{1, o.storageBinding, nonce, aead.Seal(nil, nonce, plain, []byte(o.storageBinding))}
	b, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil || len(b)+1 > maxOAuthStateBytes {
		return fail(errors.New("认证记录超过允许大小"))
	}
	if err = saveJSON(filepath.Join(o.store.Dir, oauthStateFileName), envelope); err != nil {
		return fail(err)
	}
	o.storageError = ""
	return nil
}

func (o *OAuth) StorageError() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.storageError
}
