import { afterAll, describe, expect, test } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { acceptsGzip, cacheControlFor, staticResponse } from './static_files';

const dir = mkdtempSync(join(tmpdir(), 'crs-static-'));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

const bundle = join(dir, 'index-abc123.js');
writeFileSync(bundle, `console.log(${JSON.stringify('x'.repeat(5000))});\n`);
const tiny = join(dir, 'tiny.css');
writeFileSync(tiny, 'a{}');
const image = join(dir, 'logo.png');
writeFileSync(image, new Uint8Array(4096));

const get = (encoding?: string) =>
    new Request('http://localhost/', {
        headers: encoding ? { 'Accept-Encoding': encoding } : {},
    });

describe('cacheControlFor', () => {
    test('keeps hashed assets for good and checks the page each time', () => {
        expect(cacheControlFor('/assets/index-abc123.js')).toContain('immutable');
        expect(cacheControlFor('/index.html')).toBe('no-cache');
        expect(cacheControlFor('/favicon.svg')).toBe('no-cache');
    });
});

describe('acceptsGzip', () => {
    test('reads Accept-Encoding, q=0 included', () => {
        expect(acceptsGzip('gzip, deflate, br')).toBe(true);
        expect(acceptsGzip('br;q=1.0, gzip;q=0.8')).toBe(true);
        expect(acceptsGzip('*')).toBe(true);
        expect(acceptsGzip('gzip;q=0')).toBe(false);
        expect(acceptsGzip('gzip;q=0, *')).toBe(false);
        expect(acceptsGzip('br, *;q=0.1')).toBe(true);
        expect(acceptsGzip('*;q=0')).toBe(false);
        expect(acceptsGzip('br')).toBe(false);
        expect(acceptsGzip(null)).toBe(false);
    });
});

describe('staticResponse', () => {
    test('gzips a bundle for a browser that takes it', async () => {
        const res = await staticResponse(get('gzip, br'), bundle, '/assets/index-abc123.js');
        expect(res.headers.get('Content-Encoding')).toBe('gzip');
        expect(res.headers.get('Cache-Control')).toContain('immutable');
        expect(res.headers.get('Vary')).toBe('Accept-Encoding');
        expect(res.headers.get('Content-Type')).toContain('javascript');
        const body = new Uint8Array(await res.arrayBuffer());
        expect(body.length).toBeLessThan(Bun.file(bundle).size);
        expect(new TextDecoder().decode(Bun.gunzipSync(body))).toBe(await Bun.file(bundle).text());
    });

    test('sends it as it is otherwise', async () => {
        const res = await staticResponse(get(), bundle, '/assets/index-abc123.js');
        expect(res.headers.get('Content-Encoding')).toBeNull();
        expect(await res.text()).toBe(await Bun.file(bundle).text());
    });

    test("doesn't gzip what's tiny or already compressed", async () => {
        for (const path of [tiny, image]) {
            const res = await staticResponse(get('gzip'), path, '/assets/x');
            expect(res.headers.get('Content-Encoding')).toBeNull();
        }
    });

    test('gzips again once the file changes', async () => {
        const page = join(dir, 'index.html');
        writeFileSync(page, `<html>${'a'.repeat(2000)}</html>`);
        const first = await staticResponse(get('gzip'), page, '/index.html');
        expect(first.headers.get('Cache-Control')).toBe('no-cache');
        expect(
            new TextDecoder().decode(Bun.gunzipSync(new Uint8Array(await first.arrayBuffer())))
        ).toContain('aaa');
        await Bun.sleep(5);
        writeFileSync(page, `<html>${'b'.repeat(2000)}</html>`);
        const second = await staticResponse(get('gzip'), page, '/index.html');
        expect(
            new TextDecoder().decode(Bun.gunzipSync(new Uint8Array(await second.arrayBuffer())))
        ).toContain('bbb');
    });
});
