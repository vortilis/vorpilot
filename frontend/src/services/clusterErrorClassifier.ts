/**
 * Cluster Error Classifier
 *
 * Parses raw Kubernetes cluster connection errors and provides
 * user-friendly messages with solutions for common issues.
 *
 * Supports: GKE, EKS, AKS, DOKS, and generic Kubernetes errors.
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
  category: ErrorCategory
  shortMessage: string
  solution: string
  rawError: string
}

interface ErrorPattern {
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
    pattern: /kubeconfig does not load for context /i,
    category: 'config',
    shortMessage: 'Kubeconfig does not load',
    solution: 'Fix the kubeconfig file named in the error',
  },

  // ==================== GKE ====================
  {
    pattern: /gke-gcloud-auth-plugin.*not found|executable gke-gcloud-auth-plugin not found/i,
    category: 'auth-plugin',
    shortMessage: 'GKE auth plugin not installed',
    solution: 'Install gke-gcloud-auth-plugin via gcloud components or package manager',
  },
  {
    pattern: /gcp auth plugin has been removed/i,
    category: 'config',
    shortMessage: 'GKE auth plugin deprecated',
    solution: 'Update kubeconfig with: gcloud container clusters get-credentials',
  },

  // ==================== EKS ====================
  {
    pattern: /aws-iam-authenticator.*not found|executable aws-iam-authenticator not found/i,
    category: 'auth-plugin',
    shortMessage: 'AWS IAM authenticator not installed',
    solution: 'Install aws-iam-authenticator and add to PATH',
  },
  {
    pattern: /NoCredentialProviders|no valid providers in chain/i,
    category: 'credentials',
    shortMessage: 'AWS credentials not found',
    solution: 'Configure AWS credentials with aws configure or set environment variables',
  },
  {
    pattern: /InvalidClientTokenId|security token.*invalid/i,
    category: 'credentials',
    shortMessage: 'AWS token invalid',
    solution: 'Refresh AWS credentials and check IAM permissions',
  },
  {
    pattern: /AccessDenied.*sts|sts.*AccessDenied/i,
    category: 'credentials',
    shortMessage: 'AWS STS access denied',
    solution: 'Check IAM role permissions and trust policy',
  },

  // ==================== AKS ====================
  {
    pattern: /executable kubelogin not found|kubelogin.*not found/i,
    category: 'auth-plugin',
    shortMessage: 'Azure kubelogin not installed',
    solution: 'Install kubelogin with: az aks install-cli',
  },
  {
    pattern: /Azure auth plugin has been removed/i,
    category: 'config',
    shortMessage: 'AKS auth plugin deprecated',
    solution: 'Convert kubeconfig with: kubelogin convert-kubeconfig',
  },

  // ==================== DOKS (DigitalOcean) ====================
  {
    pattern: /doctl.*access token.*required/i,
    category: 'credentials',
    shortMessage: 'DigitalOcean token required',
    solution: 'Authenticate with: doctl auth init',
  },
  {
    pattern: /exec plugin.*invalid apiVersion/i,
    category: 'config',
    shortMessage: 'DOKS config outdated',
    solution: 'Re-save kubeconfig with: doctl kubernetes cluster kubeconfig save',
  },

  // ==================== Certificate errors ====================
  {
    pattern: /x509.*certificate.*expired/i,
    category: 'certificate',
    shortMessage: 'Certificate expired',
    solution: 'Renew cluster certificates or re-fetch kubeconfig',
  },
  {
    pattern: /x509.*unknown authority|certificate signed by unknown authority/i,
    category: 'certificate',
    shortMessage: 'Unknown certificate authority',
    solution: 'Verify CA certificate in kubeconfig matches cluster',
  },
  {
    pattern: /x509.*certificate.*not yet valid/i,
    category: 'certificate',
    shortMessage: 'Certificate not yet valid',
    solution: 'Check system clock synchronization',
  },
  {
    pattern: /x509/i,
    category: 'certificate',
    shortMessage: 'Certificate error',
    solution: 'Check cluster certificates and kubeconfig CA data',
  },

  // ==================== Network errors ====================
  {
    pattern: /connection refused/i,
    category: 'network',
    shortMessage: 'Connection refused',
    solution: 'Verify cluster is running and API server port is accessible',
  },
  {
    pattern: /i\/o timeout/i,
    category: 'network',
    shortMessage: 'Connection timeout',
    solution: 'Check network connectivity, firewall rules, or VPN connection',
  },
  {
    pattern: /context deadline exceeded/i,
    category: 'network',
    shortMessage: 'Request timeout',
    solution: 'API server may be overloaded or network is slow',
  },
  {
    pattern: /no route to host/i,
    category: 'network',
    shortMessage: 'No route to host',
    solution: 'Check network configuration and cluster endpoint',
  },
  {
    pattern: /dial tcp.*lookup.*no such host|no such host/i,
    category: 'network',
    shortMessage: 'DNS resolution failed',
    solution: 'Verify cluster hostname is resolvable',
  },
  {
    pattern: /network is unreachable/i,
    category: 'network',
    shortMessage: 'Network unreachable',
    solution: 'Check network connection and routing',
  },

  // ==================== Auth/Permission errors ====================
  {
    pattern: /token.*expired|expired.*token/i,
    category: 'credentials',
    shortMessage: 'Token expired',
    solution: 'Refresh authentication token',
  },
  {
    pattern: /Unauthorized|401/i,
    category: 'credentials',
    shortMessage: 'Authentication failed',
    solution: 'Re-authenticate to cluster, credentials may be invalid or expired',
  },
  {
    pattern: /Forbidden.*cannot|cannot.*Forbidden/i,
    category: 'permission',
    shortMessage: 'Permission denied',
    solution: 'Check RBAC role bindings for your user',
  },
  {
    pattern: /User.*cannot.*resource|cannot list|cannot get|cannot watch/i,
    category: 'permission',
    shortMessage: 'Insufficient permissions',
    solution: 'Request cluster admin to grant required RBAC permissions',
  },

  // ==================== Config errors ====================
  {
    pattern: /invalid configuration|invalid kubeconfig/i,
    category: 'config',
    shortMessage: 'Invalid kubeconfig',
    solution: 'Re-generate kubeconfig from cluster provider',
  },
  {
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
      category: 'unknown',
      shortMessage: 'Unknown error',
      solution: 'No error details available',
      rawError: '',
    }
  }

  for (const errorPattern of ERROR_PATTERNS) {
    if (errorPattern.pattern.test(rawError)) {
      return {
        category: errorPattern.category,
        shortMessage: errorPattern.shortMessage,
        solution: errorPattern.solution,
        rawError,
      }
    }
  }

  // Fallback: unknown error - show full raw error
  return {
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
