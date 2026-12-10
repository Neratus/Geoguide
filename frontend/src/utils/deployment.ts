// Both SPA builds share code, but have independent cookie paths and tab coordination.
export const deploymentPrefix = typeof window !== "undefined" &&
    /^\/mirror(?:\/|$)/.test(window.location?.pathname ?? "") ? "/mirror" : "";
export const apiBase = `${deploymentPrefix}/api/v1`;
export const deploymentPath = (path: string) => `${deploymentPrefix}${path}`;
