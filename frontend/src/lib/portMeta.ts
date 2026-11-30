/**
 * Port metadata for known services
 *
 * Provides protocol detection, browser-openable flag, and service labels
 * for common ports used in Kubernetes environments.
 */

export type PortProtocol = 'http' | 'https' | 'tcp'

export interface PortMeta {
  /** Protocol for URL building (http/https) or tcp for non-browser */
  protocol: PortProtocol
  /** Human-readable service label */
  label: string
  /** Whether "Open in Browser" makes sense for this port */
  browserOpen: boolean
  /** Lucide icon name (optional, for future use) */
  icon?: string
}

/**
 * Known ports database
 * Sources: IANA, common Kubernetes services
 */
const KNOWN_PORTS: Record<number, PortMeta> = {
  // HTTP/HTTPS Web
  80: { protocol: 'http', label: 'HTTP', browserOpen: true, icon: 'Globe' },
  443: { protocol: 'https', label: 'HTTPS', browserOpen: true, icon: 'Lock' },
  8080: { protocol: 'http', label: 'HTTP', browserOpen: true, icon: 'Globe' },
  8443: { protocol: 'https', label: 'HTTPS', browserOpen: true, icon: 'Lock' },

  // Development servers & Dashboards
  3000: { protocol: 'http', label: 'Grafana/Dev', browserOpen: true, icon: 'BarChart' },
  3001: { protocol: 'http', label: 'Dev Server', browserOpen: true, icon: 'Code' },
  4000: { protocol: 'http', label: 'Dev Server', browserOpen: true, icon: 'Code' },
  5000: { protocol: 'http', label: 'Dev Server', browserOpen: true, icon: 'Code' },
  5173: { protocol: 'http', label: 'Vite', browserOpen: true, icon: 'Zap' },
  5174: { protocol: 'http', label: 'Vite', browserOpen: true, icon: 'Zap' },
  8000: { protocol: 'http', label: 'Dev Server', browserOpen: true, icon: 'Code' },
  8888: { protocol: 'http', label: 'Dev Server', browserOpen: true, icon: 'Code' },

  // Kubernetes & Infrastructure
  6443: { protocol: 'https', label: 'K8s API', browserOpen: false, icon: 'Server' },
  10250: { protocol: 'https', label: 'Kubelet', browserOpen: false, icon: 'Server' },
  10255: { protocol: 'http', label: 'Kubelet RO', browserOpen: true, icon: 'Server' },
  2379: { protocol: 'tcp', label: 'etcd', browserOpen: false, icon: 'Database' },
  2380: { protocol: 'tcp', label: 'etcd peer', browserOpen: false, icon: 'Database' },

  // Databases - Relational
  5432: { protocol: 'tcp', label: 'PostgreSQL', browserOpen: false, icon: 'Database' },
  3306: { protocol: 'tcp', label: 'MySQL', browserOpen: false, icon: 'Database' },
  1433: { protocol: 'tcp', label: 'SQL Server', browserOpen: false, icon: 'Database' },
  1521: { protocol: 'tcp', label: 'Oracle', browserOpen: false, icon: 'Database' },
  5433: { protocol: 'tcp', label: 'PostgreSQL', browserOpen: false, icon: 'Database' },

  // Databases - NoSQL
  27017: { protocol: 'tcp', label: 'MongoDB', browserOpen: false, icon: 'Database' },
  27018: { protocol: 'tcp', label: 'MongoDB', browserOpen: false, icon: 'Database' },
  6379: { protocol: 'tcp', label: 'Redis', browserOpen: false, icon: 'Database' },
  6380: { protocol: 'tcp', label: 'Redis', browserOpen: false, icon: 'Database' },
  11211: { protocol: 'tcp', label: 'Memcached', browserOpen: false, icon: 'Database' },
  9042: { protocol: 'tcp', label: 'Cassandra', browserOpen: false, icon: 'Database' },
  7000: { protocol: 'tcp', label: 'Cassandra', browserOpen: false, icon: 'Database' },
  8529: { protocol: 'http', label: 'ArangoDB', browserOpen: true, icon: 'Database' },
  7474: { protocol: 'http', label: 'Neo4j', browserOpen: true, icon: 'Database' },
  7687: { protocol: 'tcp', label: 'Neo4j Bolt', browserOpen: false, icon: 'Database' },
  9200: { protocol: 'http', label: 'Elasticsearch', browserOpen: true, icon: 'Search' },
  9300: { protocol: 'tcp', label: 'ES Transport', browserOpen: false, icon: 'Search' },
  5601: { protocol: 'http', label: 'Kibana', browserOpen: true, icon: 'BarChart' },
  8086: { protocol: 'http', label: 'InfluxDB', browserOpen: true, icon: 'Database' },
  9999: { protocol: 'http', label: 'ClickHouse HTTP', browserOpen: true, icon: 'Database' },
  9000: { protocol: 'tcp', label: 'ClickHouse', browserOpen: false, icon: 'Database' },

  // Message Queues & Streaming
  9092: { protocol: 'tcp', label: 'Kafka', browserOpen: false, icon: 'MessageSquare' },
  2181: { protocol: 'tcp', label: 'ZooKeeper', browserOpen: false, icon: 'Network' },
  5672: { protocol: 'tcp', label: 'RabbitMQ', browserOpen: false, icon: 'MessageSquare' },
  15672: { protocol: 'http', label: 'RabbitMQ UI', browserOpen: true, icon: 'MessageSquare' },
  4222: { protocol: 'tcp', label: 'NATS', browserOpen: false, icon: 'MessageSquare' },
  8222: { protocol: 'http', label: 'NATS Monitor', browserOpen: true, icon: 'MessageSquare' },
  6650: { protocol: 'tcp', label: 'Pulsar', browserOpen: false, icon: 'MessageSquare' },
  8081: { protocol: 'http', label: 'Schema Registry', browserOpen: true, icon: 'FileJson' },

  // Monitoring & Observability
  9090: { protocol: 'http', label: 'Prometheus', browserOpen: true, icon: 'Activity' },
  9091: { protocol: 'http', label: 'Pushgateway', browserOpen: true, icon: 'Activity' },
  3100: { protocol: 'http', label: 'Loki', browserOpen: true, icon: 'FileText' },
  9411: { protocol: 'http', label: 'Zipkin', browserOpen: true, icon: 'Activity' },
  16686: { protocol: 'http', label: 'Jaeger', browserOpen: true, icon: 'Activity' },
  14268: { protocol: 'http', label: 'Jaeger Collector', browserOpen: false, icon: 'Activity' },
  4317: { protocol: 'tcp', label: 'OTLP gRPC', browserOpen: false, icon: 'Activity' },
  4318: { protocol: 'http', label: 'OTLP HTTP', browserOpen: true, icon: 'Activity' },
  55681: { protocol: 'http', label: 'OTLP Legacy', browserOpen: true, icon: 'Activity' },

  // Dashboards & UI
  9093: { protocol: 'http', label: 'Alertmanager', browserOpen: true, icon: 'Activity' },

  // API & Service Mesh
  8001: { protocol: 'http', label: 'kubectl proxy', browserOpen: true, icon: 'Server' },
  15000: { protocol: 'http', label: 'Envoy Admin', browserOpen: true, icon: 'Network' },
  15001: { protocol: 'tcp', label: 'Envoy', browserOpen: false, icon: 'Network' },
  15010: { protocol: 'tcp', label: 'Istio XDS', browserOpen: false, icon: 'Network' },
  15014: { protocol: 'http', label: 'Istio Citadel', browserOpen: true, icon: 'Network' },
  20001: { protocol: 'http', label: 'Kiali', browserOpen: true, icon: 'Network' },
  8200: { protocol: 'http', label: 'Vault', browserOpen: true, icon: 'Lock' },
  8500: { protocol: 'http', label: 'Consul', browserOpen: true, icon: 'Network' },

  // CI/CD
  8082: { protocol: 'http', label: 'Argo CD', browserOpen: true, icon: 'GitBranch' },
  5050: { protocol: 'http', label: 'Registry UI', browserOpen: true, icon: 'Package' },

  // Storage
  9001: { protocol: 'http', label: 'MinIO Console', browserOpen: true, icon: 'HardDrive' },
  9002: { protocol: 'http', label: 'MinIO', browserOpen: true, icon: 'HardDrive' },

  // Mail
  25: { protocol: 'tcp', label: 'SMTP', browserOpen: false, icon: 'Mail' },
  465: { protocol: 'tcp', label: 'SMTPS', browserOpen: false, icon: 'Mail' },
  587: { protocol: 'tcp', label: 'SMTP Submit', browserOpen: false, icon: 'Mail' },
  143: { protocol: 'tcp', label: 'IMAP', browserOpen: false, icon: 'Mail' },
  993: { protocol: 'tcp', label: 'IMAPS', browserOpen: false, icon: 'Mail' },
  110: { protocol: 'tcp', label: 'POP3', browserOpen: false, icon: 'Mail' },
  995: { protocol: 'tcp', label: 'POP3S', browserOpen: false, icon: 'Mail' },

  // gRPC (commonly used ports)
  50051: { protocol: 'tcp', label: 'gRPC', browserOpen: false, icon: 'Cpu' },
  50052: { protocol: 'tcp', label: 'gRPC', browserOpen: false, icon: 'Cpu' },

  // Misc
  22: { protocol: 'tcp', label: 'SSH', browserOpen: false, icon: 'Terminal' },
  53: { protocol: 'tcp', label: 'DNS', browserOpen: false, icon: 'Globe' },
  88: { protocol: 'tcp', label: 'Kerberos', browserOpen: false, icon: 'Key' },
  389: { protocol: 'tcp', label: 'LDAP', browserOpen: false, icon: 'Users' },
  636: { protocol: 'tcp', label: 'LDAPS', browserOpen: false, icon: 'Users' },
}

/**
 * Default metadata for unknown ports
 */
const DEFAULT_META: PortMeta = {
  protocol: 'http',
  label: 'Unknown',
  browserOpen: true,
  icon: 'Circle',
}

/**
 * Get metadata for a port number
 *
 * Returns known port info or applies heuristics for common patterns.
 */
export function getPortMeta(port: number): PortMeta {
  // Exact match
  if (KNOWN_PORTS[port]) {
    return KNOWN_PORTS[port]
  }

  // Heuristics for common port ranges
  // 8xxx - typically HTTP services
  if (port >= 8000 && port <= 8999) {
    return { protocol: 'http', label: 'HTTP', browserOpen: true, icon: 'Globe' }
  }

  // 9xxx - typically metrics/monitoring (HTTP)
  if (port >= 9000 && port <= 9999) {
    return { protocol: 'http', label: 'Metrics', browserOpen: true, icon: 'Activity' }
  }

  // 3xxx - typically dev servers or APIs
  if (port >= 3000 && port <= 3999) {
    return { protocol: 'http', label: 'Service', browserOpen: true, icon: 'Code' }
  }

  // 5xxx - mixed, but many are databases
  if (port >= 5000 && port <= 5999) {
    return { protocol: 'http', label: 'Service', browserOpen: true, icon: 'Server' }
  }

  // Default: assume HTTP, allow browser open
  return DEFAULT_META
}

/**
 * Build URL for a local port forward
 */
export function buildLocalUrl(port: number): string {
  const meta = getPortMeta(port)
  if (meta.protocol === 'tcp') {
    // For TCP-only ports, still return a localhost reference
    return `localhost:${port}`
  }
  return `${meta.protocol}://localhost:${port}`
}

/**
 * Check if port is suitable for "Open in Browser" action
 */
export function isBrowserOpenable(port: number): boolean {
  return getPortMeta(port).browserOpen
}
