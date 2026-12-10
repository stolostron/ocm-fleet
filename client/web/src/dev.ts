type RefreshHook = {
  renderers: Map<number, unknown>;
  inject(renderer: unknown): number;
};

const { __REACT_DEVTOOLS_GLOBAL_HOOK__: hook } =
  globalThis as typeof globalThis & {
    __REACT_DEVTOOLS_GLOBAL_HOOK__?: RefreshHook;
  };

if (hook) {
  // The Refresh shim hands out renderer IDs but doesn't record them. Keep
  // React DOM discoverable by refresh runtimes loaded later by remote bundles.
  const inject = hook.inject;
  hook.inject = function (renderer) {
    const id = inject.call(this, renderer);
    this.renderers.set(id, renderer);
    return id;
  };
}

import("./bootstrap");
