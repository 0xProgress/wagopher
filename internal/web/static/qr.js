// Minimal zero-dependency QR Code SVG encoder (Byte mode, ECC Level L, Versions 1-10)
(function (global) {
    "use strict";

    // Total codewords, ECC codewords per block, and block count for Versions 1..10 (Level L)
    const VERSION_INFO = [
        null,
        { size: 21, total: 26, ecc: 7, data: 19, align: [] },
        { size: 25, total: 44, ecc: 10, data: 34, align: [6, 18] },
        { size: 29, total: 70, ecc: 15, data: 55, align: [6, 22] },
        { size: 33, total: 100, ecc: 20, data: 80, align: [6, 26] },
        { size: 37, total: 134, ecc: 26, data: 108, align: [6, 30] },
        { size: 41, total: 172, ecc: 36, data: 136, align: [6, 34] },
        { size: 45, total: 196, ecc: 40, data: 156, align: [6, 22, 38] },
        { size: 49, total: 242, ecc: 48, data: 194, align: [6, 24, 42] },
        { size: 53, total: 292, ecc: 60, data: 232, align: [6, 26, 46] },
        { size: 57, total: 346, ecc: 72, data: 274, align: [6, 28, 50] },
    ];

    // Block splits for Versions 6..10 (Level L) where multiple RS blocks are required
    const BLOCK_SPLITS = {
        1: [[19, 7]],
        2: [[34, 10]],
        3: [[55, 15]],
        4: [[80, 20]],
        5: [[108, 26]],
        6: [
            [68, 18],
            [68, 18],
        ],
        7: [
            [78, 20],
            [78, 20],
        ],
        8: [
            [97, 24],
            [97, 24],
        ],
        9: [
            [116, 30],
            [116, 30],
        ],
        10: [
            [68, 18],
            [68, 18],
            [69, 18],
            [69, 18],
        ],
    };

    // Precomputed Format Info bits for Level L (01) and Masks 0..7 (BCH(15,5) masked with 0x5412)
    const FORMAT_BITS = [
        0x77c4, 0x72f3, 0x7daa, 0x789d, 0x662f, 0x6318, 0x6c41, 0x6976,
    ];

    // Precomputed Version Info bits for Versions 7..10 (Golay(18,6))
    const VERSION_BITS = {
        7: 0x07c94,
        8: 0x085bc,
        9: 0x09a99,
        10: 0x0a4d3,
    };

    // GF(256) with primitive polynomial 0x11d
    const GF_EXP = new Uint8Array(512);
    const GF_LOG = new Uint8Array(256);
    (function initGF() {
        let x = 1;
        for (let i = 0; i < 255; i++) {
            GF_EXP[i] = x;
            GF_LOG[x] = i;
            x <<= 1;
            if (x & 0x100) x ^= 0x11d;
        }
        for (let i = 255; i < 512; i++) {
            GF_EXP[i] = GF_EXP[i - 255];
        }
    })();

    function gfMul(a, b) {
        if (a === 0 || b === 0) return 0;
        return GF_EXP[GF_LOG[a] + GF_LOG[b]];
    }

    function rsGeneratorPoly(degree) {
        let poly = [1];
        for (let i = 0; i < degree; i++) {
            const next = new Array(poly.length + 1).fill(0);
            const factor = GF_EXP[i];
            for (let j = 0; j < poly.length; j++) {
                next[j] ^= poly[j];
                next[j + 1] ^= gfMul(poly[j], factor);
            }
            poly = next;
        }
        return poly;
    }

    function rsEncode(dataBytes, eccLen) {
        const gen = rsGeneratorPoly(eccLen);
        const buf = new Uint8Array(dataBytes.length + eccLen);
        buf.set(dataBytes);
        for (let i = 0; i < dataBytes.length; i++) {
            const coef = buf[i];
            if (coef !== 0) {
                for (let j = 1; j < gen.length; j++) {
                    buf[i + j] ^= gfMul(gen[j], coef);
                }
            }
        }
        return buf.slice(dataBytes.length);
    }

    function encodeData(text) {
        const bytes = new TextEncoder().encode(text);
        let version = 0;
        for (let v = 1; v <= 10; v++) {
            const overhead = v <= 9 ? 2 : 3;
            if (bytes.length + overhead <= VERSION_INFO[v].data) {
                version = v;
                break;
            }
        }
        if (!version) return null;

        const info = VERSION_INFO[version];
        const bits = [];
        const pushBits = (val, len) => {
            for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
        };

        // Byte mode indicator (0100)
        pushBits(0b0100, 4);
        pushBits(bytes.length, version <= 9 ? 8 : 16);
        for (let i = 0; i < bytes.length; i++) pushBits(bytes[i], 8);

        const maxBits = info.data * 8;
        const termLen = Math.min(4, maxBits - bits.length);
        pushBits(0, termLen);
        while (bits.length % 8 !== 0) bits.push(0);

        const codewords = [];
        for (let i = 0; i < bits.length; i += 8) {
            let byte = 0;
            for (let b = 0; b < 8; b++) byte = (byte << 1) | bits[i + b];
            codewords.push(byte);
        }

        const pads = [0xec, 0x11];
        let padIdx = 0;
        while (codewords.length < info.data) {
            codewords.push(pads[padIdx++ & 1]);
        }

        // Split into RS blocks and interleave
        const splits = BLOCK_SPLITS[version];
        const dataBlocks = [];
        const eccBlocks = [];
        let offset = 0;
        for (const [dLen, eLen] of splits) {
            const slice = Uint8Array.from(codewords.slice(offset, offset + dLen));
            offset += dLen;
            dataBlocks.push(slice);
            eccBlocks.push(rsEncode(slice, eLen));
        }

        const interleaved = [];
        const maxDataLen = Math.max(...dataBlocks.map((b) => b.length));
        for (let i = 0; i < maxDataLen; i++) {
            for (const blk of dataBlocks) {
                if (i < blk.length) interleaved.push(blk[i]);
            }
        }
        const maxEccLen = Math.max(...eccBlocks.map((b) => b.length));
        for (let i = 0; i < maxEccLen; i++) {
            for (const blk of eccBlocks) {
                if (i < blk.length) interleaved.push(blk[i]);
            }
        }

        return { version, size: info.size, align: info.align, codewords: interleaved };
    }

    function buildMatrix(encoded) {
        const { version, size, align, codewords } = encoded;
        // modules: 0 = light, 1 = dark; isFunc: true if reserved function pattern
        const modules = Array.from({ length: size }, () => new Uint8Array(size));
        const isFunc = Array.from({ length: size }, () => new Uint8Array(size));

        const setFunc = (r, c, dark) => {
            if (r >= 0 && r < size && c >= 0 && c < size) {
                modules[r][c] = dark ? 1 : 0;
                isFunc[r][c] = 1;
            }
        };

        const drawFinder = (top, left) => {
            for (let dr = -1; dr <= 7; dr++) {
                for (let dc = -1; dc <= 7; dc++) {
                    const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
                    const onBorder = dr === 0 || dr === 6 || dc === 0 || dc === 6;
                    const inCore = dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4;
                    setFunc(top + dr, left + dc, inOuter && (onBorder || inCore));
                }
            }
        };

        drawFinder(0, 0);
        drawFinder(0, size - 7);
        drawFinder(size - 7, 0);

        // Alignment patterns
        for (let i = 0; i < align.length; i++) {
            for (let j = 0; j < align.length; j++) {
                const cr = align[i];
                const cc = align[j];
                if (isFunc[cr][cc]) continue;
                for (let dr = -2; dr <= 2; dr++) {
                    for (let dc = -2; dc <= 2; dc++) {
                        const dark =
                            Math.abs(dr) === 2 ||
                            Math.abs(dc) === 2 ||
                            (dr === 0 && dc === 0);
                        setFunc(cr + dr, cc + dc, dark);
                    }
                }
            }
        }

        // Timing patterns
        for (let i = 8; i < size - 8; i++) {
            if (!isFunc[6][i]) setFunc(6, i, i % 2 === 0);
            if (!isFunc[i][6]) setFunc(i, 6, i % 2 === 0);
        }

        // Reserve format info areas & dark module
        setFunc(size - 8, 8, 1);
        for (let i = 0; i < 9; i++) {
            if (i !== 6) {
                isFunc[8][i] = 1;
                isFunc[i][8] = 1;
            }
        }
        for (let i = 0; i < 8; i++) {
            isFunc[8][size - 1 - i] = 1;
            isFunc[size - 1 - i][8] = 1;
        }

        // Reserve version info for v >= 7
        if (version >= 7) {
            const vBits = VERSION_BITS[version];
            for (let i = 0; i < 18; i++) {
                const bit = (vBits >>> i) & 1;
                const a = Math.floor(i / 3);
                const b = size - 11 + (i % 3);
                setFunc(a, b, bit);
                setFunc(b, a, bit);
            }
        }

        // Zig-zag data placement
        const dataBits = [];
        for (const cw of codewords) {
            for (let b = 7; b >= 0; b--) dataBits.push((cw >>> b) & 1);
        }

        let bitIdx = 0;
        let upward = true;
        for (let right = size - 1; right >= 1; right -= 2) {
            if (right === 6) right = 5;
            for (let step = 0; step < size; step++) {
                const r = upward ? size - 1 - step : step;
                for (let dx = 0; dx < 2; dx++) {
                    const c = right - dx;
                    if (!isFunc[r][c]) {
                        modules[r][c] = bitIdx < dataBits.length ? dataBits[bitIdx++] : 0;
                    }
                }
            }
            upward = !upward;
        }

        // Evaluate all 8 masks and pick lowest penalty
        const maskFns = [
            (r, c) => (r + c) % 2 === 0,
            (r) => r % 2 === 0,
            (_, c) => c % 3 === 0,
            (r, c) => (r + c) % 3 === 0,
            (r, c) => (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
            (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
            (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
            (r, c) => (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
        ];

        let bestMask = 0;
        let bestScore = Infinity;
        let bestGrid = null;

        for (let m = 0; m < 8; m++) {
            const grid = modules.map((row) => new Uint8Array(row));
            const fn = maskFns[m];
            for (let r = 0; r < size; r++) {
                for (let c = 0; c < size; c++) {
                    if (!isFunc[r][c] && fn(r, c)) grid[r][c] ^= 1;
                }
            }
            applyFormatBits(grid, size, FORMAT_BITS[m]);
            const score = scoreMatrix(grid, size);
            if (score < bestScore) {
                bestScore = score;
                bestMask = m;
                bestGrid = grid;
            }
        }

        void bestMask;
        return { size, grid: bestGrid };
    }

    function applyFormatBits(grid, size, fmt) {
        for (let i = 0; i < 6; i++) grid[8][i] = (fmt >>> i) & 1;
        grid[8][7] = (fmt >>> 6) & 1;
        grid[8][8] = (fmt >>> 7) & 1;
        grid[7][8] = (fmt >>> 8) & 1;
        for (let i = 9; i < 15; i++) grid[14 - i][8] = (fmt >>> i) & 1;

        for (let i = 0; i < 8; i++) grid[size - 1 - i][8] = (fmt >>> i) & 1;
        for (let i = 8; i < 15; i++) grid[8][size - 15 + i] = (fmt >>> i) & 1;
    }

    function scoreMatrix(grid, size) {
        let penalty = 0;
        // Rule 1: adjacent runs >= 5
        for (let r = 0; r < size; r++) {
            let runColor = grid[r][0];
            let runLen = 1;
            for (let c = 1; c < size; c++) {
                if (grid[r][c] === runColor) {
                    runLen++;
                    if (runLen === 5) penalty += 3;
                    else if (runLen > 5) penalty += 1;
                } else {
                    runColor = grid[r][c];
                    runLen = 1;
                }
            }
        }
        for (let c = 0; c < size; c++) {
            let runColor = grid[0][c];
            let runLen = 1;
            for (let r = 1; r < size; r++) {
                if (grid[r][c] === runColor) {
                    runLen++;
                    if (runLen === 5) penalty += 3;
                    else if (runLen > 5) penalty += 1;
                } else {
                    runColor = grid[r][c];
                    runLen = 1;
                }
            }
        }
        // Rule 2: 2x2 blocks
        for (let r = 0; r < size - 1; r++) {
            for (let c = 0; c < size - 1; c++) {
                const v = grid[r][c];
                if (
                    v === grid[r][c + 1] &&
                    v === grid[r + 1][c] &&
                    v === grid[r + 1][c + 1]
                ) {
                    penalty += 3;
                }
            }
        }
        return penalty;
    }

    function renderQRSVG(text) {
        const encoded = encodeData(text);
        if (!encoded) return null;
        const { size, grid } = buildMatrix(encoded);
        const margin = 2;
        const dim = size + margin * 2;
        const rects = [];
        for (let r = 0; r < size; r++) {
            for (let c = 0; c < size; c++) {
                if (grid[r][c]) {
                    rects.push(`<rect x="${c + margin}" y="${r + margin}" width="1" height="1"/>`);
                }
            }
        }
        return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${dim} ${dim}" role="img" aria-label="WhatsApp Linked Devices QR Code"><rect width="${dim}" height="${dim}" fill="#ffffff"/><g fill="#0b0b0c">${rects.join("")}</g></svg>`;
    }

    global.WagopherQR = { renderSVG: renderQRSVG };
})(window);
