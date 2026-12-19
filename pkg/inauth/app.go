// Copyright 2015 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package inauth

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type appCredential struct {
	ak *AccessKey

	jti string

	signer Signer
}

func NewAppCredential(ak *AccessKey, args ...any) AppCredential {
	ac := &appCredential{
		ak:  ak,
		jti: uuid.NewString(),
	}

	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch v := arg.(type) {
		case Signer:
			ac.signer = v
		}
	}

	if ac.signer == nil {
		ac.signer = DefaultSigner
	}

	return ac
}

func (it *appCredential) AuthToken() string {

	tn := time.Now().Unix()

	hdr := TokenHeader{
		Alg: it.signer.Name(),
		Kid: it.ak.Id,
	}

	claims := AuthClaims{
		Iat: tn,
		Exp: tn + appAuthExp,
		// Nonce makes every minted token unique: the server records it on
		// first use and denies replays.
		Nonce: uuid.NewString(),
	}

	if it.ak.Type == "App" {
		claims.Jti = it.jti
	}

	signingString := bytesEncode(jsonEncode(hdr)) + "." +
		bytesEncode(jsonEncode(claims))

	bs, _ := it.signer.Sign(signingString, []byte(it.ak.Secret))

	signString := bytesEncode(bs)

	return signingString + "." + signString
}

type appValidator struct {
	at *AccessToken
	ak *AccessKey
}

func NewAppValidator(token string) (AppValidator, error) {

	at, err := ParseAccessToken(token)
	if err != nil {
		return nil, err
	}

	return &appValidator{
		at: at,
	}, nil
}

func (it *appValidator) Verify(keyMgr *AccessKeyManager) error {
	if it.ak == nil {
		ak, err := it.at.Verify(keyMgr)
		if err != nil {
			return err
		}
		it.ak = ak
	}
	return nil
}

func (it *appValidator) AccessKey() *AccessKey {
	if it.ak != nil {
		return it.ak
	}
	return &AccessKey{} // empty access key
}

func (it *appValidator) Allow(scopes ...string) bool {
	if it.ak != nil {
		return it.ak.Allow(scopes...)
	}
	return false
}

func AppContext(ctx context.Context) AppValidator {
	if v := ctx.Value(appAuthContextKey); v != nil {
		if av, ok := v.(AppValidator); ok {
			return av
		}
	}
	return &appValidator{} // empty validator
}

func NewAppContext(ctx context.Context, av AppValidator) context.Context {
	return context.WithValue(ctx, appAuthContextKey, av)
}
