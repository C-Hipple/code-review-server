// Serving the built frontend (frontend/dist, or the copy embedded in the
// compiled binary). Vite names everything under /assets/ by its content hash,
// so those files never change under the same name: the browser keeps them for
// good, which also lets Chrome reuse the code it compiled from the bundle last
// time instead of parsing 1.5 MB of JavaScript on every load. index.html keeps
// no such promise — it names the current build's assets — so it is checked
// with the bridge each time. Text is gzipped for a browser that takes it, once
// per file: a phone on the Wi-Fi then fetches a third of the bytes.

import type { BunFile } from 'bun';

const IMMUTABLE = 'public, max-age=31536000, immutable';
const REVALIDATE = 'no-cache';

const COMPRESSIBLE = /\.(?:js|mjs|css|html|svg|json|txt|map|wasm)$/i;
// Below this, gzip's framing costs more than it saves.
const MIN_COMPRESS_BYTES = 1024;

/** The Cache-Control a built file is served with. */
export function cacheControlFor(urlPath: string): string {
    return urlPath.startsWith('/assets/') ? IMMUTABLE : REVALIDATE;
}

/** Whether the request's Accept-Encoding takes gzip. */
export function acceptsGzip(acceptEncoding: string | null): boolean {
    if (!acceptEncoding) return false;
    return acceptEncoding.split(',').some(part => {
        const [coding, ...params] = part.trim().toLowerCase().split(';');
        if (coding !== 'gzip' && coding !== '*') return false;
        const q = params.map(p => p.trim()).find(p => p.startsWith('q='));
        return !q || parseFloat(q.slice(2)) > 0;
    });
}

// Gzipped bytes by file, kept while the file is unchanged on disk.
const gzipped = new Map<string, { modified: number; bytes: Uint8Array }>();

async function gzipOf(path: string, file: BunFile): Promise<Uint8Array> {
    const modified = file.lastModified;
    const hit = gzipped.get(path);
    if (hit && hit.modified === modified) return hit.bytes;
    const bytes = Bun.gzipSync(new Uint8Array(await file.arrayBuffer()));
    gzipped.set(path, { modified, bytes });
    return bytes;
}

/**
 * The response for a built file at `filePath`, served as `urlPath`, to `req`.
 * The caller has checked the file exists.
 */
export async function staticResponse(
    req: Request,
    filePath: string,
    urlPath: string
): Promise<Response> {
    const file = Bun.file(filePath);
    const headers: Record<string, string> = {
        'Cache-Control': cacheControlFor(urlPath),
        Vary: 'Accept-Encoding',
    };
    if (file.type) headers['Content-Type'] = file.type;
    if (
        COMPRESSIBLE.test(filePath) &&
        file.size >= MIN_COMPRESS_BYTES &&
        acceptsGzip(req.headers.get('accept-encoding'))
    ) {
        const body = await gzipOf(filePath, file);
        return new Response(body, {
            headers: { ...headers, 'Content-Encoding': 'gzip' },
        });
    }
    return new Response(file, { headers });
}
