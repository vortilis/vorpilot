/**
 * Cluster Error Classifier
 *
 * Parses raw Kubernetes cluster connection errors and provides
 * user-friendly messages with solutions for common issues.
 *
 * Supports: GKE, EKS, AKS, DOKS, OKE, Yandex Cloud, Teleport and generic
 * Kubernetes errors. Each pattern carries a stable `id`: the cluster page
 * (features/clusters/lib/clusterFixes.ts) picks its commands by it, never by
 * the wording of the messages.
 */

export type ErrorCategory =
  | 'auth-plugin'    // Missing authentication plugin
  | 'credentials'    // Credentials/token issues
  | 'certificate'    // Certificate problems
  | 'network'        // Network connectivity issues
  | 'permission'     // RBAC/access denied
  | 'config'         // Kubeconfig issues
  | 'unknown'

export interface ClassifiedError {
  /** Stable kind of the error ('unknown' when no pattern matched, 'none' for no text). */
  id: string
  category: ErrorCategory
  shortMessage: string
  solution: string
  rawError: string
}

interface ErrorPattern {
  id: string
  pattern: RegExp
  category: ErrorCategory
  shortMessage: string
  solution: string
}

/**
 * Error patterns ordered by specificity (most specific first).
 * Generic patterns should be at the end.
 */
const ERROR_PATTERNS: ErrorPattern[] = [
  // ==================== Kubeconfig that does not load ====================
  // Scout reads the files anew for each client; files broken since fail in a
  // frame of their own, "kubeconfig does not load for context …: <path>:
  // <what is wrong>" (rawRestConfigForContext). Keyed on the frame, not on
  // the description's words, which belong to Go. First: the path is free text
  // and could hold any word the patterns below look for.
  {
    id: 'kubeconfig-load',
    pattern: /kubeconfig does not load for context /i,
    category: 'config',
    shortMessage: 'Kubeconfig does not load',
    solution: 'Fix the kubeconfig file named in the error',
  },

  // ==================== GKE ====================
  {
    id: 'gke-plugin-missing',
    pattern: /gke-gcloud-auth-plugin.*not found|executable gke-gcloud-auth-plugin not found/i,
    category: 'auth-plugin',
    shortMessage: 'GKE auth plugin not installed',
    solution: 'Install gke-gcloud-auth-plugin via gcloud components or package manager',
  },
  {
    id: 'gke-gcp-provider-removed',
    pattern: /gcp auth plugin has been removed/i,
    category: 'config',
    shortMessage: 'GKE auth plugin deprecated',
    solution: 'Update kubeconfig with: gcloud container clusters get-credentials',
  },
  {
    // gcloud's own refresh failing: the user's Google sign-in ended.
    id: 'gcloud-reauth',
    // Not a bare invalid_grant: every OAuth plugin (Azure, OIDC) answers with it.
    pattern: /Reauthentication (failed|required)|problem refreshing your current auth tokens|gcloud auth login|google.*invalid_grant|invalid_grant.*google/i,
    category: 'credentials',
    shortMessage: 'Google Cloud sign-in expired',
    solution: 'Sign in again with: gcloud auth login',
  },
  {
    id: 'gcloud-adc',
    pattern: /could not find default credentials|application-default login/i,
    category: 'credentials',
    shortMessage: 'Google Cloud application default credentials missing',
    solution: 'Sign in with: gcloud auth application-default login',
  },

  // ==================== EKS ====================
  {
    id: 'aws-iam-authenticator-missing',
    pattern: /aws-iam-authenticator.*not found|executable aws-iam-authenticator not found/i,
    category: 'auth-plugin',
    shortMessage: 'AWS IAM authenticator not installed',
    solution: 'Install aws-iam-authenticator and add to PATH',
  },
  {
    // Before the generic expired-token pattern: "Token has expired and refresh failed".
    id: 'aws-sso-expired',
    pattern: /SSO session.*(expired|invalid)|retrieving token from sso|aws sso login|sso.*token.*expired/i,
    category: 'credentials',
    shortMessage: 'AWS SSO session expired',
    solution: 'Sign in again with: aws sso login',
  },
  {
    id: 'aws-no-credentials',
    pattern: /NoCredentialProviders|no valid providers in chain|Unable to locate credentials/i,
    category: 'credentials',
    shortMessage: 'AWS credentials not found',
    solution: 'Configure AWS credentials with aws configure or set environment variables',
  },
  {
    id: 'aws-token-invalid',
    pattern: /InvalidClientTokenId|security token.*invalid/i,
    category: 'credentials',
    shortMessage: 'AWS token invalid',
    solution: 'Refresh AWS credentials and check IAM permissions',
  },
  {
    id: 'aws-sts-denied',
    pattern: /AccessDenied.*sts|sts.*AccessDenied/i,
    category: 'credentials',
    shortMessage: 'AWS STS access denied',
    solution: 'Check IAM role permissions and trust policy',
  },

  // ==================== AKS ====================
  {
    id: 'kubelogin-missing',
    pattern: /executable kubelogin not found|kubelogin.*not found/i,
    category: 'auth-plugin',
    shortMessage: 'Azure kubelogin not installed',
    solution: 'Install kubelogin with: az aks install-cli',
  },
  {
    id: 'azure-provider-removed',
    pattern: /Azure auth plugin has been removed/i,
    category: 'config',
    shortMessage: 'AKS auth plugin deprecated',
    solution: 'Convert kubeconfig with: kubelogin convert-kubeconfig',
  },
  {
    id: 'azure-login',
    pattern: /AADSTS\d+|az login|AzureCLICredential/i,
    category: 'credentials',
    shortMessage: 'Azure sign-in expired',
    solution: 'Sign in again with: az login',
  },

  // ==================== DOKS (DigitalOcean) ====================
  {
    id: 'doctl-token',
    pattern: /doctl.*access token.*required/i,
    category: 'credentials',
    shortMessage: 'DigitalOcean token required',
    solution: 'Authenticate with: doctl auth init',
  },
  {
    id: 'exec-api-version',
    pattern: /exec plugin.*invalid apiVersion/i,
    category: 'config',
    shortMessage: 'DOKS config outdated',
    solution: 'Re-save kubeconfig with: doctl kubernetes cluster kubeconfig save',
  },

  // ==================== OKE, Yandex Cloud, Teleport ====================
  {
    id: 'oci-session',
    pattern: /NotAuthenticated|oci session|session token.*(expired|invalid)/i,
    category: 'credentials',
    shortMessage: 'Oracle Cloud session expired',
    solution: 'Refresh it with: oci session refresh',
  },
  {
    id: 'yc-auth',
    pattern: /\byc\b.*(init|profile|token)|iam token.*(expired|invalid)/i,
    category: 'credentials',
    shortMessage: 'Yandex Cloud sign-in expired',
    solution: 'Sign in again with: yc init',
  },
  {
    id: 'tsh-login',
    pattern: /not logged in|tsh login|teleport.*(expired|session)/i,
    category: 'credentials',
    shortMessage: 'Teleport session expired',
    solution: 'Sign in again with: tsh login',
  },

  // A plugin the kubeconfig names that is not installed, after the
  // provider-specific ones above.
  {
    id: 'exec-not-found',
    pattern: /executable file not found|exec: .* not found|executable .* not found/i,
    category: 'auth-plugin',
    shortMessage: 'Sign-in plugin not installed',
    solution: 'Install the program the kubeconfig runs to sign in',
  },
  // The plugin ran and exited with an error; its own message is not in the
  // text (client-go keeps only the exit code). Usually its sign-in expired.
  {
    id: 'exec-failed',
    pattern: /executable .* failed with exit code/i,
    category: 'credentials',
    shortMessage: 'The sign-in program failed',
    solution: 'Run it in a terminal to see its message, usually an expired sign-in',
  },

  // ==================== Certificate errors ====================
  // Go says "has expired or is not yet valid" for both and tells them apart only
  // by "current time … is before …" (not yet valid) or "… is after …" (expired).
  {
    id: 'cert-not-yet-valid',
    pattern: /x509.*not yet valid.*is before/i,
    category: 'certificate',
    shortMessage: 'Certificate not yet valid',
    solution: 'Check system clock synchronization',
  },
  {
    id: 'cert-expired',
    pattern: /x509.*certificate.*expired/i,
    category: 'certificate',
    shortMessage: 'Certificate expired',
    solution: 'Renew cluster certificates or re-fetch kubeconfig',
  },
  {
    id: 'cert-unknown-authority',
    pattern: /x509.*unknown authority|certificate signed by unknown authority/i,
    category: 'certificate',
    shortMessage: 'Unknown certificate authority',
    solution: 'Verify CA certificate in kubeconfig matches cluster',
  },
  {
    id: 'cert-error',
    pattern: /x509/i,
    category: 'certificate',
    shortMessage: 'Certificate error',
    solution: 'Check cluster certificates and kubeconfig CA data',
  },

  // ==================== Network errors ====================
  {
    id: 'net-refused',
    pattern: /connection refused/i,
    category: 'network',
    shortMessage: 'Connection refused',
    solution: 'Verify cluster is running and API server port is accessible',
  },
  {
    id: 'net-timeout',
    // Go's HTTP client words one timeout several ways, by when it struck: an
    // i/o timeout, a dial still waiting ("request canceled while waiting for
    // connection"), the TLS handshake, or its Client.Timeout (alone, or after
    // "context deadline exceeded"). All are the network's, before net-deadline.
    pattern: /i\/o timeout|request canceled while waiting for connection|TLS handshake timeout|Client\.Timeout exceeded/i,
    category: 'network',
    shortMessage: 'Connection timeout',
    solution: 'Check network connectivity, firewall rules, or VPN connection',
  },
  {
    id: 'net-deadline',
    pattern: /context deadline exceeded/i,
    category: 'network',
    shortMessage: 'Request timeout',
    solution: 'API server may be overloaded or network is slow',
  },
  {
    id: 'net-no-route',
    pattern: /no route to host/i,
    category: 'network',
    shortMessage: 'No route to host',
    solution: 'Check network configuration and cluster endpoint',
  },
  {
    id: 'net-dns',
    pattern: /dial tcp.*lookup.*no such host|no such host/i,
    category: 'network',
    shortMessage: 'DNS resolution failed',
    solution: 'Verify cluster hostname is resolvable',
  },
  {
    id: 'net-unreachable',
    pattern: /network is unreachable/i,
    category: 'network',
    shortMessage: 'Network unreachable',
    solution: 'Check network connection and routing',
  },

  // ==================== API server answers ====================
  {
    id: 'api-throttled',
    pattern: /Too Many Requests|\b429\b|rate limit/i,
    category: 'network',
    shortMessage: 'API server is throttling requests',
    solution: 'Wait a moment and retry',
  },
  {
    id: 'api-server-error',
    pattern: /\b50[0234]\b|Internal Server Error|Bad Gateway|Service Unavailable|Gateway Timeout|currently unable to handle the request/i,
    category: 'network',
    shortMessage: 'API server error',
    solution: 'The API server answered with an error; retry in a moment',
  },

  // ==================== Auth/Permission errors ====================
  {
    id: 'token-expired',
    pattern: /token.*expired|expired.*token/i,
    category: 'credentials',
    shortMessage: 'Token expired',
    solution: 'Refresh authentication token',
  },
  {
    id: 'unauthorized',
    pattern: /Unauthorized|401/i,
    category: 'credentials',
    shortMessage: 'Authentication failed',
    solution: 'Re-authenticate to cluster, credentials may be invalid or expired',
  },
  {
    id: 'forbidden',
    pattern: /Forbidden.*cannot|cannot.*Forbidden/i,
    category: 'permission',
    shortMessage: 'Permission denied',
    solution: 'Check RBAC role bindings for your user',
  },
  {
    id: 'insufficient-permissions',
    pattern: /User.*cannot.*resource|cannot list|cannot get|cannot watch/i,
    category: 'permission',
    shortMessage: 'Insufficient permissions',
    solution: 'Request cluster admin to grant required RBAC permissions',
  },

  // ==================== Config errors ====================
  {
    id: 'invalid-kubeconfig',
    pattern: /invalid configuration|invalid kubeconfig/i,
    category: 'config',
    shortMessage: 'Invalid kubeconfig',
    solution: 'Re-generate kubeconfig from cluster provider',
  },
  {
    id: 'context-not-found',
    pattern: /context.*not found|no context/i,
    category: 'config',
    shortMessage: 'Context not found',
    solution: 'Check kubeconfig contexts and set correct current-context',
  },
]

/**
 * Classifies a raw error message into a user-friendly format.
 *
 * @param rawError - The original error message from the cluster
 * @returns ClassifiedError with shortMessage, solution, and category
 */
export function classifyClusterError(rawError: string): ClassifiedError {
  if (!rawError || rawError.trim() === '') {
    return {
      id: 'none',
      category: 'unknown',
      shortMessage: 'Unknown error',
      solution: 'No error details available',
      rawError: '',
    }
  }

  for (const errorPattern of ERROR_PATTERNS) {
    if (errorPattern.pattern.test(rawError)) {
      return {
        id: errorPattern.id,
        category: errorPattern.category,
        shortMessage: errorPattern.shortMessage,
        solution: errorPattern.solution,
        rawError,
      }
    }
  }

  // Fallback: unknown error - show full raw error
  return {
    id: 'unknown',
    category: 'unknown',
    shortMessage: 'Connection error',
    solution: rawError,
    rawError,
  }
}

/**
 * Checks if an error is classified (not unknown).
 */
export function isKnownError(error: ClassifiedError): boolean {
  return error.category !== 'unknown'
}
