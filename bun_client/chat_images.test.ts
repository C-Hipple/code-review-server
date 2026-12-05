import { describe, expect, test } from 'bun:test';
import { parseChatImageParams } from './chat_images';

const file = 'images/0123456789abcdef0123456789abcdef.png';

describe('parseChatImageParams', () => {
    test('takes a chat and one of its image files', () => {
        expect(parseChatImageParams(new URLSearchParams({ chat: 'c1', file }))).toEqual({
            chat: 'c1',
            file,
        });
        for (const ext of ['jpg', 'gif', 'webp']) {
            const f = `images/0123456789abcdef.${ext}`;
            expect(parseChatImageParams(new URLSearchParams({ chat: 'c1', file: f }))?.file).toBe(
                f
            );
        }
    });

    test('turns away anything else', () => {
        for (const params of [
            { file },
            { chat: 'c1' },
            { chat: '', file },
            { chat: 'c1', file: 'pr.diff' },
            { chat: 'c1', file: 'images/../pr.diff' },
            { chat: 'c1', file: '../../etc/passwd' },
            { chat: 'c1', file: 'images/0123456789abcdef.svg' },
            { chat: 'c1', file: `/abs/${file}` },
            { chat: 'x'.repeat(101), file },
        ]) {
            expect(parseChatImageParams(new URLSearchParams(params))).toBeNull();
        }
    });
});
