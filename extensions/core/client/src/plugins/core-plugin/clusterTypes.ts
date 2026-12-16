import type { ClusterResource, ResourceResult } from "@ocm-fleet/common";

export interface ClusterRow {
  result: ResourceResult<ClusterResource>;
  id: string;
  service: string;
}

const STATE_LABELS: Record<
  string,
  { text: string; color: "blue" | "green" | "orange" | "red" | "grey" }
> = {
  CREATING: { text: "Creating", color: "blue" },
  ACTIVE: { text: "Active", color: "green" },
  DELETING: { text: "Deleting", color: "orange" },
  DELETED: { text: "Deleted", color: "blue" },
  FAILED: { text: "Failed", color: "red" },
  PAUSED_AUTH: { text: "Paused", color: "orange" },
  RUNNING: { text: "Running", color: "green" },
  PROVISIONING: { text: "Provisioning", color: "blue" },
  ERROR: { text: "Error", color: "red" },
  DEGRADED: { text: "Degraded", color: "orange" },
};

const DEFAULT_STATE_LABEL = { text: "Unknown", color: "grey" } as const;

const HEALTHY_STATES = new Set(["ACTIVE", "RUNNING"]);
const FAILURE_STATES = new Set(["ERROR", "DEGRADED", "FAILED"]);
const TRANSIENT_STATES = new Set(["CREATING", "DELETING", "PROVISIONING"]);

export function stateLabel(
  state: string | undefined,
  underlyingState?: string,
) {
  if (!state) return DEFAULT_STATE_LABEL;
  const label = STATE_LABELS[state] ?? DEFAULT_STATE_LABEL;
  if (state === "PAUSED_AUTH" && underlyingState) {
    const base = STATE_LABELS[underlyingState];
    if (base) {
      return { ...label, text: `${base.text} (Paused)` };
    }
  }
  return label;
}

export function isFailureState(state: string | undefined): boolean {
  return !!state && FAILURE_STATES.has(state);
}

export function isTransientState(state: string | undefined): boolean {
  return !!state && TRANSIENT_STATES.has(state);
}

export function formatTime(iso: string | undefined): string {
  if (!iso) return "—";
  return new Date(iso).toLocaleString();
}

// Console links come from provider inventory observations; only plain
// https URLs may be opened from the console UI.
export function isHttpsUrl(value: unknown): value is string {
  if (typeof value !== "string" || !value.startsWith("https://")) return false;
  try {
    const parsed = new URL(value);
    return parsed.protocol === "https:" && parsed.hostname !== "";
  } catch {
    return false;
  }
}

export function extractService(canonicalName: string): string {
  const match = canonicalName.match(/^\/\/([^/]+)\//);
  return match?.[1] ?? "";
}

const SERVICE_LABELS: Record<string, string> = {
  "kind.open-cluster-management.io": "Kind",
  "kubernetes.open-cluster-management.io": "Kubernetes",
};

export function serviceLabel(service: string): string {
  return SERVICE_LABELS[service] ?? service;
}

// Services whose clusters expose the standard addon cluster API and can be
// deleted from the shared Clusters page. Other providers own their
// lifecycle actions.
export function isSupportedService(service: string): boolean {
  return Object.prototype.hasOwnProperty.call(SERVICE_LABELS, service);
}

export function isHealthyState(state: string | undefined): boolean {
  return !!state && HEALTHY_STATES.has(state);
}

export function buildAddonBasePath(service: string): string {
  if (!Object.prototype.hasOwnProperty.call(SERVICE_LABELS, service)) {
    throw new Error(`Unsupported cluster service: ${service}`);
  }
  return `/apis/${service}/v1alpha`;
}

export function deriveClusterState(
  resource: ClusterResource,
): string | undefined {
  if (resource.pauseReason) return "PAUSED_AUTH";
  if (resource.state) return resource.state;
  const observedState = resource.observation?.state;
  if (typeof observedState === "string") return observedState;
  const ready = resource.conditions?.Ready;
  if (ready?.status === "True") return "RUNNING";
  if (ready?.status === "False") return "ERROR";
  return undefined;
}

// Providers report the cluster's actual creation time through inventory;
// createTime only reflects when the resource row first appeared.
export function clusterCreatedAt(
  resource: ClusterResource,
): string | undefined {
  const observed = resource.observation?.createdAt;
  return typeof observed === "string" ? observed : resource.createTime;
}
