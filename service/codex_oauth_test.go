package service

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func codexTestJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	b, err := common.Marshal(claims)
	require.NoError(t, err)
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(b) + ".test-signature"
}

func TestRefreshCodexChannelUsesCustomURLAndPersistsRotatedCredential(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB; sqlDB, _ := db.DB(); sqlDB.Close() })
	access := codexTestJWT(t, map[string]any{"exp": time.Now().Add(10 * 24 * time.Hour).Unix()})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/auth.openai.com/oauth/token", r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "refresh_token", r.Form.Get("grant_type"))
		assert.Equal(t, "old-refresh", r.Form.Get("refresh_token"))
		assert.Equal(t, codexOAuthClientID, r.Form.Get("client_id"))
		body, err := common.Marshal(map[string]any{"access_token": access, "refresh_token": "rotated-refresh"})
		require.NoError(t, err)
		w.Write(body)
	}))
	defer upstream.Close()
	ch := model.Channel{Type: constant.ChannelTypeCodex, Name: "test-codex", Key: `{"access_token":"old-access","refresh_token":"old-refresh","account_id":"account-42"}`}
	ch.SetSetting(dto.ChannelSettings{CodexOAuthTokenURL: upstream.URL + "/auth.openai.com/oauth/token"})
	require.NoError(t, db.Create(&ch).Error)
	key, _, err := RefreshCodexChannelCredential(context.Background(), ch.Id, CodexCredentialRefreshOptions{})
	require.NoError(t, err)
	assert.Equal(t, access, key.AccessToken)
	assert.Equal(t, "rotated-refresh", key.RefreshToken)
	var saved model.Channel
	require.NoError(t, db.First(&saved, ch.Id).Error)
	savedKey, err := parseCodexOAuthKey(saved.Key)
	require.NoError(t, err)
	assert.Equal(t, key, savedKey)
	assert.NotEmpty(t, key.Expired)
	assert.NotEmpty(t, key.LastRefresh)
}

func TestCodexRefreshDefaultsAndOptionalRefreshToken(t *testing.T) {
	oldClient := httpClient
	t.Cleanup(func() { httpClient = oldClient })
	access := codexTestJWT(t, map[string]any{"exp": time.Now().Add(time.Hour).Unix()})
	httpClient = &http.Client{Transport: codexTestTransport(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, codexOAuthTokenURL, r.URL.String())
		recorder := httptest.NewRecorder()
		body, err := common.Marshal(map[string]string{"access_token": access})
		require.NoError(t, err)
		recorder.Write(body)
		return recorder.Result(), nil
	})}
	result, err := RefreshCodexOAuthToken(context.Background(), "existing-refresh")
	require.NoError(t, err)
	assert.Equal(t, "existing-refresh", result.RefreshToken)
	assert.Equal(t, access, result.AccessToken)
}

type codexTestTransport func(*http.Request) (*http.Response, error)

func (f codexTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
