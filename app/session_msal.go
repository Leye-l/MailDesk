package main

import (
	"bytes"
	"context"
	"errors"
	msalerrors "github.com/AzureAD/microsoft-authentication-library-for-go/apps/errors"
	"net/http"
	"strings"
	"time"

	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/cache"
	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/public"
)

const maxMSALSessionBytes = 80 << 10

var errSessionLogin = errors.New("微软登录缓存不可用，请重新登录此发件账号")

// One private MSAL client and opaque snapshot per call. Only the caller's
// protected workspace store may supply a snapshot. MSAL may Export before
// identity verification, so these callbacks must never write to disk.
type sessionMSALCache struct{ data []byte }

func (c *sessionMSALCache) Replace(ctx context.Context, dst cache.Unmarshaler, _ cache.ReplaceHints) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(c.data) != 0 && dst.Unmarshal(c.data) != nil {
		return errSessionLogin
	}
	return ctx.Err()
}

func (c *sessionMSALCache) Export(ctx context.Context, src cache.Marshaler, _ cache.ExportHints) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := src.Marshal()
	if err != nil || len(data) == 0 || len(data) > maxMSALSessionBytes {
		clear(data)
		return errSessionLogin
	}
	if err := ctx.Err(); err != nil {
		clear(data)
		return err
	}
	clear(c.data)
	c.data = data
	return nil
}

func sdkSessionIdentity(ctx context.Context, app, tenant, sender string, saved []byte, force bool, options ...public.Option) (public.AuthResult, []byte, error) {
	return sdkSessionWith(ctx, app, tenant, sender, saved, force, nil, options...)
}

// A cache miss after an earlier login is not permission to open a browser.
// Only an explicit new login or a mailbox with no saved session uses the UI.
func sdkSessionWith(ctx context.Context, app, tenant, sender string, saved []byte, force bool,
	ui func(context.Context, public.Client) (public.AuthResult, error), options ...public.Option) (public.AuthResult, []byte, error) {
	if err := ctx.Err(); err != nil {
		return public.AuthResult{}, nil, signInError(err)
	}
	if !address(sender) {
		return public.AuthResult{}, nil, errors.New("请先选择有效的发件邮箱")
	}
	tenant, err := directory(tenant)
	if err != nil {
		return public.AuthResult{}, nil, err
	}
	silent := !force && len(saved) != 0
	timeout := 3 * time.Minute
	staged := &sessionMSALCache{}
	defer func() { clear(staged.data) }()
	if silent {
		if len(saved) > maxMSALSessionBytes {
			return public.AuthResult{}, nil, errSessionLogin
		}
		// MSAL doesn't call Export when it satisfied a request from cache.
		staged.data = bytes.Clone(saved)
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := newMailClient(app, tenant, append(options, public.WithCache(staged))...)
	if err != nil {
		return public.AuthResult{}, nil, err
	}
	var result public.AuthResult
	var home string
	if silent {
		accounts, e := client.Accounts(ctx)
		if ctx.Err() != nil {
			return public.AuthResult{}, nil, signInError(ctx.Err())
		}
		if e != nil || len(accounts) != 1 || accounts[0].HomeAccountID == "" ||
			!strings.EqualFold(accounts[0].PreferredUsername, sender) ||
			!strings.EqualFold(accounts[0].Realm, tenant) {
			return public.AuthResult{}, nil, errSessionLogin
		}
		home = accounts[0].HomeAccountID
		result, err = client.AcquireTokenSilent(ctx, []string{"Mail.Send"}, public.WithSilentAccount(accounts[0]))
		if err != nil {
			err = silentAuthorizationError(err)
		}
	} else if ui == nil {
		result, err = interactive(ctx, client, public.WithLoginHint(sender))
	} else {
		result, err = ui(ctx, client)
		if err != nil {
			err = signInError(err)
		}
	}
	if ctx.Err() != nil {
		return public.AuthResult{}, nil, signInError(ctx.Err())
	}
	if err != nil {
		return public.AuthResult{}, nil, err
	}
	if err = verifyIdentity(result, sender); err != nil {
		return public.AuthResult{}, nil, err
	}
	if len(staged.data) == 0 || result.Account.HomeAccountID == "" ||
		!strings.EqualFold(result.Account.Realm, tenant) ||
		(silent && result.Account.HomeAccountID != home) {
		return public.AuthResult{}, nil, errSessionLogin
	}
	return result, bytes.Clone(staged.data), nil
}

// Inspect the SDK's structured HTTP status before sanitizing its diagnostic.
// Never expose or decode tokens, opaque caches, or provider error descriptions.
func silentAuthorizationError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var call msalerrors.CallErr
	if errors.As(err, &call) && call.Resp != nil && (call.Resp.StatusCode == http.StatusTooManyRequests || call.Resp.StatusCode >= 500) {
		return &authorizationError{message: "微软静默续期暂时不可用，授权保留并稍后重试"}
	}
	text := strings.ToLower(err.Error())
	for _, code := range []string{"invalid_grant", "interaction_required", "login_required", "consent_required", "invalid_client", "aadsts50076", "aadsts50079", "aadsts700082", "no token found", "no account"} {
		if strings.Contains(text, code) {
			return &authorizationError{message: errSessionLogin.Error(), permanent: true, cause: errSessionLogin}
		}
	}
	return &authorizationError{message: "微软静默续期暂时失败，授权保留并稍后重试"}
}
