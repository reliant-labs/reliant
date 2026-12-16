// @vitest-environment node
/**
 * Tests for file path detection and parsing
 */

import { describe, it, expect } from 'vitest';
import { parseFilePath, parseTypedPath, detectFilePaths, isFilePath, normalizeFilePath } from '../filePath';

describe('parseFilePath', () => {
  it('should parse absolute path', () => {
    const result = parseFilePath('/path/to/file.ts');
    expect(result).not.toBeNull();
    expect(result?.path).toBe('/path/to/file.ts');
    expect(result?.isAbsolute).toBe(true);
    expect(result?.line).toBeUndefined();
  });

  it('should parse path with line number', () => {
    const result = parseFilePath('/path/to/file.ts:123');
    expect(result).not.toBeNull();
    expect(result?.path).toBe('/path/to/file.ts');
    expect(result?.line).toBe(123);
    expect(result?.column).toBeUndefined();
  });

  it('should parse path with line and column', () => {
    const result = parseFilePath('/path/to/file.ts:123:45');
    expect(result).not.toBeNull();
    expect(result?.path).toBe('/path/to/file.ts');
    expect(result?.line).toBe(123);
    expect(result?.column).toBe(45);
  });

  it('should parse relative path', () => {
    const result = parseFilePath('./src/file.tsx');
    expect(result).not.toBeNull();
    expect(result?.path).toBe('./src/file.tsx');
    expect(result?.isAbsolute).toBe(false);
  });

  it('parses a path in the home directory as absolute', () => {
    const result = parseFilePath('~/.reliant/scratch/c1/notes.md:12');
    expect(result?.path).toBe('~/.reliant/scratch/c1/notes.md');
    expect(result?.line).toBe(12);
    expect(result?.isAbsolute).toBe(true);
  });

  it('parses the data and media files agents write', () => {
    for (const p of ['/tmp/report.csv', '/tmp/chart.png', '/tmp/out.pdf', '/tmp/data.xlsx', '/tmp/run.log']) {
      expect(parseFilePath(p)?.path).toBe(p);
    }
  });

  it('should return null for invalid extension', () => {
    const result = parseFilePath('./path/to/file.xyz');
    expect(result).toBeNull();
  });

  // An absolute or home path names one file on the chat's machine whatever
  // its type: `go.mod`, a KCL `main.k` and a `.xyz` were not clickable.
  it('accepts any extension on an absolute or home path', () => {
    for (const p of ['/srv/app/go.mod', '/repo/deploy/kcl/dev/main.k', '/path/to/file.xyz', '~/notes/todo.org']) {
      expect(parseFilePath(p)?.path).toBe(p);
    }
  });

  it.each(['cd /repo/a.md', 'cat ~/my notes.md', 'see /tmp/my notes.md'])(
    'rejects a command or prose prefix: %s', (text) => {
      expect(parseFilePath(text)).toBeNull();
    },
  );

  it('does not take a version number for an extension', () => {
    expect(parseFilePath('/api/v1.2')).toBeNull();
  });

  it('parses the scratch path of a chat on its machine', () => {
    const p = '/home/workspace/.reliant/scratch/e0032190-5df1-5643-917c-4e000c1dca28/assistant/DECISIONS.md';
    expect(parseFilePath(`${p}:12`)).toMatchObject({ path: p, line: 12, isAbsolute: true });
  });

  it('should return null for non-string input', () => {
    const result = parseFilePath(null as any);
    expect(result).toBeNull();
  });
});

describe('detectFilePaths', () => {
  it('should detect absolute paths in text', () => {
    const text = 'Please check /src/components/App.tsx for errors';
    const results = detectFilePaths(text);
    expect(results).toHaveLength(1);
    expect(results[0].parsed.path).toBe('/src/components/App.tsx');
  });

  it('detects a scratch path in the home directory whole', () => {
    const results = detectFilePaths('Wrote ~/.reliant/scratch/c1/summary.md and /tmp/out.csv');
    expect(results.map(r => r.parsed.path)).toEqual(['~/.reliant/scratch/c1/summary.md', '/tmp/out.csv']);
  });

  it('should detect relative paths in text', () => {
    const text = 'Edit the file ./config/settings.json';
    const results = detectFilePaths(text);
    expect(results).toHaveLength(1);
    expect(results[0].parsed.path).toBe('./config/settings.json');
  });

  it('should detect paths with line numbers', () => {
    const text = 'Error at /src/App.tsx:45';
    const results = detectFilePaths(text);
    expect(results).toHaveLength(1);
    expect(results[0].parsed.path).toBe('/src/App.tsx');
    expect(results[0].parsed.line).toBe(45);
  });

  it('should detect multiple paths in text', () => {
    const text = 'Compare /src/file1.ts with ./src/file2.ts';
    const results = detectFilePaths(text);
    expect(results).toHaveLength(2);
    expect(results[0].parsed.path).toBe('/src/file1.ts');
    expect(results[1].parsed.path).toBe('./src/file2.ts');
  });

  it('finds a path only where a word starts', () => {
    // Not "/IP.txt" or "/app.ts": nobody wrote those absolute paths.
    expect(detectFilePaths('TCP/IP.txt and src/app.ts')).toEqual([]);
    expect(detectFilePaths('(see /tmp/out.csv)').map(r => r.parsed.path)).toEqual(['/tmp/out.csv']);
  });

  it('detects a long absolute path whole, with its line', () => {
    const p = '/home/workspace/.reliant/scratch/e0032190-5df1-5643-917c-4e000c1dca28/assistant/DECISIONS.md';
    const results = detectFilePaths(`Decisions are in ${p}:40.`);
    expect(results).toHaveLength(1);
    expect(results[0].parsed).toMatchObject({ path: p, line: 40 });
  });

  it('should return empty array for text without paths', () => {
    const text = 'This is just regular text with no file paths';
    const results = detectFilePaths(text);
    expect(results).toHaveLength(0);
  });
});

describe('isFilePath', () => {
  it('should return true for valid file paths', () => {
    expect(isFilePath('/path/to/file.ts')).toBe(true);
    expect(isFilePath('./file.tsx')).toBe(true);
    expect(isFilePath('config.json')).toBe(true);
  });

  it('should return false for invalid paths', () => {
    expect(isFilePath('not-a-file')).toBe(false);
    expect(isFilePath('')).toBe(false);
    expect(isFilePath(null as any)).toBe(false);
  });
});

describe('normalizeFilePath', () => {
  it('should remove leading ./', () => {
    expect(normalizeFilePath('./src/file.ts')).toBe('/src/file.ts');
  });

  it('should add leading / for non-absolute paths', () => {
    expect(normalizeFilePath('src/file.ts')).toBe('/src/file.ts');
  });

  it('should preserve absolute paths', () => {
    expect(normalizeFilePath('/src/file.ts')).toBe('/src/file.ts');
  });
});

describe('parseTypedPath', () => {
  it('parses an absolute path with no extension', () => {
    expect(parseTypedPath('/srv/app/Makefile')).toMatchObject({ path: '/srv/app/Makefile', isAbsolute: true });
  });

  it('parses a home path with a line and column', () => {
    expect(parseTypedPath('~/.reliant/scratch/c1/notes.md:12:3')).toMatchObject({
      path: '~/.reliant/scratch/c1/notes.md',
      line: 12,
      column: 3,
      isAbsolute: true,
    });
  });

  it('drops quotes, backticks and a file:// scheme', () => {
    expect(parseTypedPath('  "/tmp/a b.md"  ')?.path).toBe('/tmp/a b.md');
    expect(parseTypedPath('`/tmp/out.csv:4`')).toMatchObject({ path: '/tmp/out.csv', line: 4 });
    expect(parseTypedPath('file:///tmp/a%20b.md')?.path).toBe('/tmp/a b.md');
  });

  it('leaves relative text and directories to the search', () => {
    expect(parseTypedPath('src/app.tsx')).toBeNull();
    expect(parseTypedPath('./src/app.tsx')).toBeNull();
    expect(parseTypedPath('/')).toBeNull();
    expect(parseTypedPath('~')).toBeNull();
    expect(parseTypedPath('/home/me/')).toBeNull();
  });
});
