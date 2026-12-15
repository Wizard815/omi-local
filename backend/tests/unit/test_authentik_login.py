"""utils/authentik_login.py and its hook in utils/local_auth.py: an Authentik
password opens an existing local Omi account; nothing else does."""

import json

import httpx
import pytest
from fastapi import HTTPException

import database.redis_db as redis_db
import utils.authentik_login as authentik_login
import utils.local_auth as local_auth


def fake_authentik(good_user='blake', good_password='right-password', mfa=False):
    """A tiny stand-in for Authentik's flow executor: identification, then password."""
    state = {'user': None, 'step': 'id'}

    def handler(request: httpx.Request):
        if request.method == 'GET':
            comp = {'id': 'ak-stage-identification', 'pw': 'ak-stage-password', 'done': 'xak-flow-redirect', 'mfa': 'ak-stage-authenticator-validate'}[state['step']]
            body = {'component': comp, 'password_fields': False}
            if state.get('error'):
                body['response_errors'] = {'password': [{'string': 'Invalid password'}]}
            return httpx.Response(200, json=body)
        data = json.loads(request.content)
        if data['component'] == 'ak-stage-identification':
            state['user'] = data['uid_field']
            state['step'] = 'pw'
        elif data['component'] == 'ak-stage-password':
            if state['user'] == good_user and data['password'] == good_password:
                state['step'] = 'mfa' if mfa else 'done'
                state['error'] = False
            else:
                state['error'] = True
        return httpx.Response(302, headers={'Location': str(request.url)})

    return httpx.Client(transport=httpx.MockTransport(handler), follow_redirects=True)


@pytest.fixture
def on(monkeypatch):
    monkeypatch.setenv('OMI_AUTHENTIK_URL', 'http://authentik.test')
    monkeypatch.setenv('OMI_AUTHENTIK_USERS', 'blake=wizard')


def test_check_password_walks_the_flow(on):
    assert authentik_login.check_password('blake', 'right-password', client=fake_authentik())
    assert not authentik_login.check_password('blake', 'wrong', client=fake_authentik())
    assert not authentik_login.check_password('stranger', 'right-password', client=fake_authentik())
    assert not authentik_login.check_password('blake', 'right-password', client=fake_authentik(mfa=True)), 'MFA is not a plain password login'


def test_off_without_url(monkeypatch):
    monkeypatch.delenv('OMI_AUTHENTIK_URL', raising=False)
    assert not authentik_login.enabled()
    assert not authentik_login.check_password('blake', 'right-password', client=fake_authentik())


def test_mapping(on):
    assert authentik_login.local_username_for('Blake') == 'wizard'
    assert authentik_login.local_username_for('madi') == 'madi'


class _FakeRedis:
    def __init__(self):
        self.values = {}

    def get(self, key):
        return self.values.get(key)

    def incr(self, key):
        self.values[key] = int(self.values.get(key, 0)) + 1
        return self.values[key]

    def expire(self, key, seconds):
        return True

    def set(self, key, value, ex=None):
        self.values[key] = value

    def delete(self, key):
        self.values.pop(key, None)


def test_local_login_accepts_the_authentik_password_for_an_existing_account(on, monkeypatch):
    monkeypatch.setattr(redis_db, 'r', _FakeRedis())
    monkeypatch.setenv('LOCAL_AUTH_JWT_SECRET', 'x' * 40)
    wizard = local_auth.LocalAccount(username='wizard', uid='uid-wizard', password_hash=local_auth.hash_password('local-pw'))
    monkeypatch.setattr(local_auth, 'get_local_account', lambda u: wizard if u.strip().lower() == 'wizard' else None)
    monkeypatch.setattr(local_auth, '_emulator_account_uid', lambda u, p: None)
    calls = []
    monkeypatch.setattr(authentik_login, 'check_password', lambda u, p: calls.append(u) or (u == 'blake' and p == 'ak-pw'))

    tok = local_auth.authenticate_local_account('blake', 'ak-pw', client_ip='10.0.0.1')
    assert local_auth.decode_local_session_token(tok) == 'uid-wizard'
    # the local password still works, without asking Authentik
    calls.clear()
    assert local_auth.decode_local_session_token(local_auth.authenticate_local_account('wizard', 'local-pw', client_ip='10.0.0.2')) == 'uid-wizard'
    assert calls == []
    # a wrong Authentik password, or an Authentik user with no local account, is refused
    with pytest.raises(HTTPException) as e:
        local_auth.authenticate_local_account('blake', 'nope', client_ip='10.0.0.3')
    assert e.value.status_code == 401
    with pytest.raises(HTTPException):
        local_auth.authenticate_local_account('madi', 'ak-pw', client_ip='10.0.0.4')
