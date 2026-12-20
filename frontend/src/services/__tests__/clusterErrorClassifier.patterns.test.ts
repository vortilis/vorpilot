/**
 * clusterErrorClassifier.patterns.test.ts — the cloud sign-in errors the
 * cluster page gives commands for are told apart by id, ahead of the generic
 * expired-token and 401 patterns they also match.
 */
import { describe, expect, it } from 'vitest'
import { classifyClusterError } from '../clusterErrorClassifier'

describe('classifyClusterError — ids', () => {
  it.each([
    ['Reauthentication failed. cannot prompt during non-interactive execution.', 'gcloud-reauth'],
    ["There was a problem refreshing your current auth tokens: ('invalid_grant: Bad Request', {'error': 'invalid_grant'})", 'gcloud-reauth'],
    // invalid_grant alone is any OAuth plugin's answer, not Google's.
    ['AADSTS50173: The provided grant has expired. {"error":"invalid_grant"}', 'azure-login'],
    ['oauth2: "invalid_grant" "Token is not active"', 'unknown'],
    ['x509: certificate has expired or is not yet valid: current time 2026-12-05T10:00:00Z is before 2027-01-01T00:00:00Z', 'cert-not-yet-valid'],
    ['x509: certificate has expired or is not yet valid: current time 2026-12-05T10:00:00Z is after 2026-11-01T00:00:00Z', 'cert-expired'],
    ['google: could not find default credentials', 'gcloud-adc'],
    ['Error when retrieving token from sso: Token has expired and refresh failed', 'aws-sso-expired'],
    ['The SSO session associated with this profile has expired or is otherwise invalid.', 'aws-sso-expired'],
    ['Unable to locate credentials. You can configure credentials by running "aws configure".', 'aws-no-credentials'],
    ['AADSTS700082: The refresh token has expired due to inactivity.', 'azure-login'],
    ['ERROR: not logged in', 'tsh-login'],
    ['ServiceError: {"code": "NotAuthenticated"}', 'oci-session'],
    ['exec: executable kubectl-oidc_login not found', 'exec-not-found'],
    ['exec: executable gke-gcloud-auth-plugin not found', 'gke-plugin-missing'],
    ['failed to create client: exec: executable gke-gcloud-auth-plugin failed with exit code 1', 'exec-failed'],
    ['the server is currently unable to handle the request', 'api-server-error'],
    ['429 Too Many Requests', 'api-throttled'],
    ['dial tcp 10.0.0.1:6443: connect: connection refused', 'net-refused'],
    // One timeout, worded by when it struck: all the network's.
    ['Get "https://203.0.113.10/version?timeout=5s": net/http: request canceled while waiting for connection (Client.Timeout exceeded while awaiting headers)', 'net-timeout'],
    ['Get "https://203.0.113.10/version?timeout=5s": context deadline exceeded (Client.Timeout exceeded while awaiting headers)', 'net-timeout'],
    ['Get "https://203.0.113.10/version": net/http: TLS handshake timeout', 'net-timeout'],
    ['dial tcp 203.0.113.10:443: i/o timeout', 'net-timeout'],
    ['watch stream: context deadline exceeded', 'net-deadline'],
    ['Unauthorized', 'unauthorized'],
    ['', 'none'],
    ['something odd happened', 'unknown'],
  ])('%s → %s', (text, id) => {
    expect(classifyClusterError(text).id).toBe(id)
  })
})
