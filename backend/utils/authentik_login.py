"""Check a username and password against Authentik (the house's one login).

The Omi app signs in with a username and password (/v1/auth/local-login). With
OMI_AUTHENTIK_URL set, a password that isn't the local one is checked against
Authentik by walking its authentication flow headlessly (identification, then
password), the way Authentik's own login page does. On success the Authentik
user is mapped to an existing local Omi account:

    OMI_AUTHENTIK_URL=http://<authentik>:9000      # unset = off
    OMI_AUTHENTIK_FLOW=default-authentication-flow
    OMI_AUTHENTIK_USERS=blake=wizard               # Authentik name -> local username (else the same)

Nobody is created this way: the local account (seed_local_account.py) must
exist. A flow that asks for anything else (MFA, consent) counts as a failure.
Authentik records every try, so failures show up in its login alerts.
"""

from __future__ import annotations

import os
from typing import Optional

import httpx

_TIMEOUT = 10.0


def _users_map() -> dict:
    out = {}
    for pair in os.environ.get('OMI_AUTHENTIK_USERS', '').split(','):
        k, _, v = pair.partition('=')
        if k.strip() and v.strip():
            out[k.strip().lower()] = v.strip().lower()
    return out


def enabled() -> bool:
    return bool(os.environ.get('OMI_AUTHENTIK_URL', '').strip())


def local_username_for(authentik_user: str) -> str:
    u = authentik_user.strip().lower()
    return _users_map().get(u, u)


def check_password(username: str, password: str, *, client: Optional[httpx.Client] = None) -> bool:
    """True when Authentik accepts this username and password in its login flow."""
    base = os.environ.get('OMI_AUTHENTIK_URL', '').strip().rstrip('/')
    if not base or not username or not password:
        return False
    flow = os.environ.get('OMI_AUTHENTIK_FLOW', 'default-authentication-flow').strip()
    url = f'{base}/api/v3/flows/executor/{flow}/?query='
    own = client is None
    c = client or httpx.Client(timeout=_TIMEOUT, follow_redirects=True)  # each POST answers with a redirect to the next step
    try:
        r = c.get(url)
        if r.status_code != 200:
            return False

        def post(body: dict) -> dict:
            csrf = c.cookies.get('authentik_csrf') or ''
            resp = c.post(url, json=body, headers={'X-authentik-CSRF': csrf} if csrf else {})
            return resp.json() if resp.status_code == 200 else {}

        step = r.json()
        for _ in range(4):
            comp = step.get('component')
            if comp == 'xak-flow-redirect':
                return True
            if comp == 'ak-stage-identification':
                body = {'component': comp, 'uid_field': username}
                if step.get('password_fields'):
                    body['password'] = password
                step = post(body)
            elif comp == 'ak-stage-password':
                if step.get('response_errors'):
                    return False
                step = post({'component': comp, 'password': password})
                if step.get('component') == 'ak-stage-password':
                    return False  # asked again: wrong password
            else:
                return False  # MFA, consent or an error page: not a plain password login
        return False
    except (httpx.HTTPError, ValueError):
        return False
    finally:
        if own:
            c.close()
