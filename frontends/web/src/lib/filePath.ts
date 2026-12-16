/**
 * File path detection and parsing utilities
 */

export interface ParsedFilePath {
  fullPath: string;
  path: string;
  line?: number;
  lineEnd?: number; // For line ranges like :10:50
  column?: number;
  isAbsolute: boolean;
}

/**
 * Regular expression patterns for detecting file paths
 */
const FILE_PATH_PATTERNS = {
  // Absolute path with optional line:column (e.g., /path/to/file.ts:123:45)
  // Matches paths starting with / followed by one or more path segments
  absoluteWithLocation: /\/(?:[\w.@+-]+\/)*[\w.@+-]+\.[a-zA-Z0-9]+(?::\d+)?(?::\d+)?/g,
  
  // A path in the machine's home directory (e.g., ~/.reliant/scratch/c1/notes.md),
  // which agents write their scratch files under.
  homeWithLocation: /~\/(?:[\w.@+-]+\/)*[\w.@+-]+\.[a-zA-Z0-9]+(?::\d+)?(?::\d+)?/g,

  // Relative path with ./ or ../ prefix (e.g., ./src/file.ts:123, ../file.ts)
  relativeWithPrefix: /\.{1,2}\/(?:[\w.@+-]+\/)*[\w.@+-]+\.[a-zA-Z0-9]+(?::\d+)?(?::\d+)?/g,
};

/**
 * A path found in running text starts its word: the character before it is
 * not part of a word or of a longer path. Without this, "TCP/IP.txt" yielded
 * "/IP.txt" and "src/app.ts" yielded "/app.ts", absolute paths nobody wrote.
 */
function startsAWord(text: string, start: number): boolean {
  return start === 0 || !/[\w.~/:@+-]/.test(text[start - 1]);
}

/**
 * An extension of an absolute or home path: any 1-10 letters and digits with
 * at least one letter. Such a path names one file on the chat's machine
 * whatever its type (`go.mod`, `main.k`, `Gemfile.lock`), so it is not held to
 * the relative-path list below; a version number ("/v1.2") is not an
 * extension.
 */
const ABSOLUTE_EXTENSION = /^(?=[a-z0-9]*[a-z])[a-z0-9]{1,10}$/;

/**
 * Common file extensions to validate detected paths
 */
const VALID_EXTENSIONS = new Set([
  // Code files
  'ts', 'tsx', 'js', 'jsx', 'py', 'go', 'rs', 'java', 'c', 'cpp', 'h', 'hpp',
  'css', 'scss', 'sass', 'less', 'html', 'xml', 'json', 'yaml', 'yml', 'toml',
  'sh', 'bash', 'zsh', 'fish', 'ps1', 'bat', 'cmd',
  'sql', 'graphql', 'proto', 'vue', 'svelte', 'astro',
  // Documentation
  'md', 'mdx', 'txt', 'rst', 'adoc',
  // Config files
  'env', 'ini', 'conf', 'config', 'lock',
  // Build/package files
  'makefile', 'dockerfile', 'gitignore', 'editorconfig',
  // Data, logs and documents agents write (often outside the project, in
  // ~/.reliant/scratch or /tmp); the viewer previews or downloads them.
  'csv', 'tsv', 'log', 'jsonl', 'ndjson', 'ipynb', 'parquet', 'patch', 'diff',
  'xlsx', 'xls', 'docx', 'pptx', 'pdf',
  // Images, audio and video (previewed inline)
  'png', 'jpg', 'jpeg', 'gif', 'webp', 'svg', 'bmp', 'ico',
  'mp3', 'wav', 'ogg', 'mp4', 'webm', 'mov',
  // Archives (downloaded)
  'zip', 'tgz', 'gz',
]);

/**
 * Parse a file path string into its components
 */
export function parseFilePath(pathString: string): ParsedFilePath | null {
  if (!pathString || typeof pathString !== 'string') {
    return null;
  }

  const trimmed = pathString.trim();
  if (!trimmed) {
    return null;
  }

  const parsed = splitPathLocation(trimmed);
  const { path } = parsed;
  // "cd /repo/a.md" is a command that mentions a path, not a path.
  // Explicit absolute/home paths can contain spaces in directory or file names.
  if (!parsed.isAbsolute && /\s/.test(path)) {
    return null;
  }

  // Validate extension - must have a valid file extension. An absolute or
  // home path may have any (ABSOLUTE_EXTENSION); a relative one must be a
  // known kind, since "a.b" in text is far more often not a file.
  const ext = path.split('/').pop()?.split('.').slice(1).pop()?.toLowerCase();
  if (!ext) {
    return null;
  }
  if (!VALID_EXTENSIONS.has(ext) && !(parsed.isAbsolute && ABSOLUTE_EXTENSION.test(ext))) {
    return null;
  }

  // Validate it looks like a file path (not just random text with a dot)
  // Must contain at least one of: /, \, or be a simple filename.ext
  const looksLikeFilePath = 
    path.includes('/') || 
    path.includes('\\') || 
    /^[a-zA-Z0-9_.-]+\.[a-zA-Z0-9]+$/.test(path);
  
  if (!looksLikeFilePath) {
    return null;
  }

  return parsed;
}

/**
 * Parse a path a person typed or pasted to open it (the quick-open box),
 * where it is known to be a path: any absolute ("/…") or home ("~/…") path,
 * with or without an extension (`/srv/app/Makefile`), and an optional
 * `:line` or `:line:column`. Surrounding quotes or backticks and a `file://`
 * scheme are dropped, as a path copied from a terminal or a link carries them.
 *
 * Returns null for anything else: a relative query is a search, not a path.
 */
export function parseTypedPath(input: string): ParsedFilePath | null {
  if (!input || typeof input !== 'string') {
    return null;
  }
  let text = input.trim().replace(/^(["'`])(.*)\1$/, '$2').trim();
  if (text.startsWith('file://')) {
    try {
      text = decodeURIComponent(text.slice('file://'.length));
    } catch {
      text = text.slice('file://'.length);
    }
  }
  if (!text.startsWith('/') && text !== '~' && !text.startsWith('~/')) {
    return null;
  }
  const parsed = splitPathLocation(text);
  // A directory is browsed, not opened in the viewer.
  if (parsed.path === '/' || parsed.path === '~' || parsed.path.endsWith('/')) {
    return null;
  }
  return parsed;
}

/**
 * Split "path[:line[:column-or-lineEnd]]" into its parts. No validation.
 */
export function splitPathLocation(trimmed: string): ParsedFilePath {
  // Extract path and location info
  const parts = trimmed.split(':');
  const path = parts[0];
  const line = parts[1] ? parseInt(parts[1], 10) : undefined;
  
  // parts[2] could be either column or end line for a range
  // If we have 3 parts and both are numbers, treat as line:lineEnd
  // If we have 4 parts, treat as line:column or line:lineEnd depending on context
  let lineEnd: number | undefined;
  let column: number | undefined;
  
  if (parts[2]) {
    const secondNum = parseInt(parts[2], 10);
    if (!isNaN(secondNum)) {
      // Heuristic: if the second number is much larger than the first,
      // it's likely a line range (e.g., 10:50), otherwise it's a column (e.g., 10:5)
      if (line && secondNum > line && secondNum - line > 5) {
        lineEnd = secondNum;
      } else {
        column = secondNum;
      }
    }
  }

  // Check if absolute path. "~/…" is absolute too: it names a file in the
  // home directory of the machine that holds the workspace, which the
  // server expands there (file_system resolveForView), never a path to join
  // onto the workspace root.
  const isAbsolute = path.startsWith('/') || path.startsWith('~/');

  return {
    fullPath: trimmed,
    path,
    line: line && !isNaN(line) ? line : undefined,
    lineEnd: lineEnd && !isNaN(lineEnd) ? lineEnd : undefined,
    column: column && !isNaN(column) ? column : undefined,
    isAbsolute,
  };
}

/**
 * Detect file paths in text content
 * Returns array of matches with their positions
 */
export function detectFilePaths(text: string): Array<{ match: string; start: number; end: number; parsed: ParsedFilePath }> {
  if (!text || typeof text !== 'string') {
    return [];
  }

  const results: Array<{ match: string; start: number; end: number; parsed: ParsedFilePath }> = [];
  const seen = new Set<string>();

  // Try each pattern
  for (const pattern of Object.values(FILE_PATH_PATTERNS)) {
    pattern.lastIndex = 0; // Reset regex state
    let match;
    
    while ((match = pattern.exec(text)) !== null) {
      const fullMatch = match[0];
      const start = match.index;
      const end = start + fullMatch.length;
      
      // Avoid duplicates
      const key = `${start}-${end}-${fullMatch}`;
      if (seen.has(key) || !startsAWord(text, start)) {
        continue;
      }
      
      const parsed = parseFilePath(fullMatch);
      if (parsed) {
        results.push({
          match: fullMatch,
          start,
          end,
          parsed,
        });
        seen.add(key);
      }
    }
  }

  // Sort by position
  results.sort((a, b) => a.start - b.start);
  
  // Filter overlapping matches - when one match is contained within another,
  // keep the longer/more complete match. This handles cases like ./path where
  // the absolute pattern matches /path inside the relative match ./path
  const filtered = results.filter((result, i) => {
    return !results.some((other, j) => {
      if (i === j) return false;
      // Check if 'result' is fully contained within 'other'
      const resultContainedInOther = other.start <= result.start && other.end >= result.end;
      // If contained and other is longer (or same length but starts earlier), filter out result
      if (resultContainedInOther) {
        const otherIsLonger = (other.end - other.start) > (result.end - result.start);
        const sameLength = (other.end - other.start) === (result.end - result.start);
        return otherIsLonger || (sameLength && other.start < result.start);
      }
      return false;
    });
  });
  
  return filtered;
}

/**
 * Check if a string looks like a file path
 */
export function isFilePath(str: string): boolean {
  if (!str || typeof str !== 'string') {
    return false;
  }
  
  const parsed = parseFilePath(str);
  return parsed !== null;
}

/**
 * Normalize a file path for comparison
 */
export function normalizeFilePath(path: string): string {
  if (!path) {
    return '';
  }
  
  // Remove leading ./
  let normalized = path.replace(/^\.\//, '');
  
  // Ensure absolute paths start with /
  if (!normalized.startsWith('/') && !normalized.startsWith('.')) {
    normalized = '/' + normalized;
  }
  
  return normalized;
}
