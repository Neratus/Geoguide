import { deploymentPath } from "./deployment";

export function getImageUrl(
    imageUrl?: string | null
): string | undefined {
    if (!imageUrl) return undefined;
    if (imageUrl.startsWith("/media/")) return deploymentPath(imageUrl);

    try {
        const url = new URL(imageUrl);

        if (url.hostname === "seaweedfs" && url.port === "8333") {
            return deploymentPath(`/media${url.pathname}${url.search}`);
        }

        return imageUrl;
    } catch {
        return imageUrl;
    }
}
