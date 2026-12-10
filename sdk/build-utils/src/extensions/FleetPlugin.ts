import { DynamicRemotePlugin } from "@openshift/dynamic-plugin-sdk-webpack";
import type { Compiler } from "@rspack/core";

import type { FleetExtension } from "./types";
import { validateExtensionSet } from "./validate";

/** Identity and discovery data emitted into the plugin manifest. */
export type FleetPluginMetadata = {
  /** Module Federation plugin identity, e.g. "overview-plugin". */
  name: string;
  /**
   * Stable registry key; the URL segment the plugin is served under,
   * e.g. "overview" → /app/plugins/overview/.
   */
  key: string;
  /** Human-readable title shown in navigation and the plugin registry. */
  label: string;
  version: string;
  exposedModules?: Record<string, string>;
};

export type FleetPluginOptions = {
  pluginMetadata: FleetPluginMetadata;
  extensions: FleetExtension[];
  sharedModules?: Record<string, unknown>;
  moduleFederationSettings?: unknown;
  entryCallbackSettings?: unknown;
  entryScriptFilename?: string;
  pluginManifestFilename?: string;
};

type PluginManifestLike = {
  [field: string]: unknown;
};

export class FleetPlugin {
  private inner: DynamicRemotePlugin;

  constructor(options: FleetPluginOptions) {
    const { pluginMetadata } = options;
    if (
      typeof pluginMetadata.key !== "string" ||
      pluginMetadata.key === "" ||
      typeof pluginMetadata.label !== "string" ||
      pluginMetadata.label === ""
    ) {
      throw new Error(
        `FleetPlugin "${pluginMetadata.name}" is missing pluginMetadata.key or pluginMetadata.label (required for the plugin registry)`,
      );
    }

    const exposedModules = pluginMetadata.exposedModules ?? {};

    validateExtensionSet(options.extensions, exposedModules);

    this.inner = new DynamicRemotePlugin({
      ...options,
      // The SDK schema strips unknown pluginMetadata fields, so the registry
      // identity is merged into the manifest at generation time instead.
      pluginMetadata: {
        name: pluginMetadata.name,
        version: pluginMetadata.version,
        exposedModules,
      },
      transformPluginManifest: (manifest: PluginManifestLike) => ({
        ...manifest,
        key: pluginMetadata.key,
        label: pluginMetadata.label,
      }),
    } as unknown as ConstructorParameters<typeof DynamicRemotePlugin>[0]);
  }

  apply(compiler: Compiler): void {
    // rspack Compiler is structurally compatible but nominally different from webpack Compiler
    this.inner.apply(compiler as never);
  }
}
