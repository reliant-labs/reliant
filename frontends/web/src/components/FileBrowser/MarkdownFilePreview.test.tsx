import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MarkdownFilePreview } from './MarkdownFilePreview';

const mocks = vi.hoisted(() => ({ openFile: vi.fn(), openLink: vi.fn(), blob: vi.fn() }));
vi.mock('../../lib/fileOpener', () => ({ useFileOpener: () => mocks.openFile }));
vi.mock('../../lib/open-link', () => ({ openLink: mocks.openLink }));
vi.mock('../../api/fileSystem', () => ({ getFilePreviewBlob: mocks.blob }));

beforeEach(() => {
  vi.resetAllMocks();
  mocks.openLink.mockResolvedValue(undefined);
  vi.stubGlobal('URL', class extends URL {
    static createObjectURL = vi.fn(() => 'blob:preview');
    static revokeObjectURL = vi.fn();
  });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

function preview(content: string, filePath = '/repo/docs/readme.md', worktreeId: string | undefined = 'wt') {
  return render(<MarkdownFilePreview content={content} filePath={filePath} worktreeId={worktreeId} worktreePath="/repo" />);
}

describe('MarkdownFilePreview', () => {
  it('renders document GFM without chat-specific rewriting', () => {
    const { container } = preview('# Guide\n\n> A quotation\n\n- [x] Done\n- [ ] Next\n\n| Name | Value |\n| --- | --- |\n| one | two |\n\n`src/file.ts`\n\nhttps://example.com/image.png\n\n```js\nconst answer = 42;\n```');
    expect(screen.getByRole('heading', { name: 'Guide' })).toBeTruthy();
    expect(container.querySelector('blockquote')?.textContent).toContain('A quotation');
    expect(screen.getByRole('table')).toBeTruthy();
    expect(screen.getAllByRole('checkbox')).toHaveLength(2);
    expect(container.querySelector('code')?.textContent).toBe('src/file.ts');
    expect(container.querySelector('code a')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.querySelector('pre .hljs-keyword')).toBeTruthy();
  });

  it('ignores raw HTML and blocks executable, data, file and protocol-relative URLs', () => {
    const { container } = preview('<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>\n\n[bad](javascript:alert%281%29) [data](data:text/html,hi) [file](file:///etc/passwd) [remote](//example.com)\n\n![bad image](data:image/svg+xml,x)');
    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.querySelector('a')).toBeNull();
    expect(mocks.blob).not.toHaveBeenCalled();
  });

  it('resolves relative links from the document directory and passes worktree context', () => {
    preview('[Sibling](../guide/a%20b.md#heading) [Root](/repo/main.md) [Web](https://example.com) [Mail](mailto:hi@example.com)');
    fireEvent.click(screen.getByText('Sibling'));
    expect(mocks.openFile).toHaveBeenCalledWith({ path: '/repo/guide/a b.md', fullPath: '/repo/guide/a b.md', isAbsolute: true }, 'wt');
    fireEvent.click(screen.getByText('Root'));
    expect(mocks.openFile).toHaveBeenLastCalledWith({ path: '/repo/main.md', fullPath: '/repo/main.md', isAbsolute: true }, 'wt');
    fireEvent.click(screen.getByText('Web'));
    expect(mocks.openLink).toHaveBeenCalledWith('https://example.com', 'wt');
    fireEvent.click(screen.getByText('Mail'));
    expect(mocks.openLink).toHaveBeenCalledWith('mailto:hi@example.com', 'wt');
  });

  it('resolves relative document paths inside the root and handles malformed links gracefully', () => {
    preview('[Sibling](../other.md) [Malformed](bad%ZZ.md)', 'docs/readme.md');
    fireEvent.click(screen.getByText('Sibling'));
    expect(mocks.openFile).toHaveBeenCalledWith({ path: '/repo/other.md', fullPath: '/repo/other.md', isAbsolute: true }, 'wt');
    fireEvent.click(screen.getByText('Malformed'));
    expect(screen.getByRole('status').textContent).toContain('Unable');
  });

  it.each([
    '/etc/passwd', '/other-workspace/private.png', '/repo-sibling/private.png',
    '../../private.png', '../%2e%2e/private.png', '%2fetc%2fpasswd',
    '/repo/../private.png', '../../../repo-sibling/private.png',
  ])('blocks local link and image escapes: %s', (path) => {
    const { container } = preview(`[Escape](${path})\n\n![Private](${path})`);
    fireEvent.click(screen.getByText('Escape'));
    expect(mocks.openFile).not.toHaveBeenCalled();
    expect(mocks.blob).not.toHaveBeenCalled();
    expect(container.querySelector('img')).toBeNull();
    expect(screen.getByRole('status')).toHaveTextContent('Unable to open this link');
  });

  it('fails closed for local references when the worktree root is unknown', () => {
    render(<MarkdownFilePreview content={'[Local](next.md)\n\n![Local image](image.png)'} filePath="/repo/readme.md" worktreeId="wt" />);
    fireEvent.click(screen.getByText('Local'));
    expect(mocks.openFile).not.toHaveBeenCalled();
    expect(mocks.blob).not.toHaveBeenCalled();
  });

  it('does not grant a document outside the worktree access to local references', () => {
    preview('[Local](/repo/next.md)\n\n![Private](private.png)', '/other/readme.md');
    fireEvent.click(screen.getByText('Local'));
    expect(mocks.openFile).not.toHaveBeenCalled();
    expect(mocks.blob).not.toHaveBeenCalled();
  });

  it('assigns stable unique heading anchors and scrolls only within its document', () => {
    preview('# Hello World\n\n# Hello World\n\n[Jump](#hello-world-1)');
    const headings = screen.getAllByRole('heading');
    expect(headings[0].id).not.toBe(headings[1].id);
    headings[1].scrollIntoView = vi.fn();
    fireEvent.click(screen.getByText('Jump'));
    expect(headings[1].scrollIntoView).toHaveBeenCalledWith({ block: 'start' });
    expect(mocks.openFile).not.toHaveBeenCalled();
  });

  it('fetches local images through the daemon and revokes blob URLs on replacement and unmount', async () => {
    mocks.blob.mockResolvedValue(new Blob(['image'], { type: 'image/png' }));
    const { rerender, unmount } = preview('![Diagram](../assets/a%20b.png)');
    await waitFor(() => expect(screen.getByRole('img').getAttribute('src')).toBe('blob:preview'));
    expect(mocks.blob).toHaveBeenCalledWith('/repo/assets/a b.png', 'wt');
    rerender(<MarkdownFilePreview content="![Next](next.png)" filePath="/repo/docs/readme.md" worktreeId="wt2" worktreePath="/repo" />);
    await waitFor(() => expect(mocks.blob).toHaveBeenCalledWith('/repo/docs/next.png', 'wt2'));
    await waitFor(() => expect(screen.getByRole('img').getAttribute('src')).toBe('blob:preview'));
    expect(URL.revokeObjectURL).toHaveBeenCalledTimes(1);
    unmount();
    expect(URL.revokeObjectURL).toHaveBeenCalledTimes(2);
  });

  it('ignores late image responses after unmount', async () => {
    let resolve!: (blob: Blob) => void;
    mocks.blob.mockReturnValue(new Promise<Blob>(done => { resolve = done; }));
    const { unmount } = preview('![Late](late.png)');
    unmount();
    await act(async () => { resolve(new Blob(['late'])); });
    expect(URL.createObjectURL).not.toHaveBeenCalled();
  });

  it('shows graceful fallbacks for failed images and does not guess a worktree', async () => {
    mocks.blob.mockRejectedValue(new Error('missing'));
    const { rerender } = preview('![Missing](missing.png)');
    await screen.findByText('Missing (unavailable)');
    rerender(<MarkdownFilePreview content="![No context](image.png)" filePath="readme.md" />);
    expect(screen.getByText('No context (unavailable)')).toBeTruthy();
    expect(mocks.blob).toHaveBeenCalledTimes(1);
  });

  it('handles external image load and link failures', async () => {
    mocks.openLink.mockRejectedValue(new Error('offline'));
    preview('![Remote](https://example.com/a.png)\n\n[Website](https://example.com)');
    fireEvent.click(screen.getByRole('button', { name: 'Load images in this file' }));
    fireEvent.error(screen.getByRole('img'));
    expect(screen.getByText('Remote (unavailable)')).toBeTruthy();
    fireEvent.click(screen.getByText('Website'));
    await screen.findByRole('status');
    expect(mocks.blob).not.toHaveBeenCalled();
  });

  // Every way a document can name a remote image. skipHtml drops the raw HTML
  // ones altogether, before and after the click.
  const REMOTE = [
    '![inline](https://img.invalid/inline.png)',
    '![by reference][ref]',
    '[ref]: https://img.invalid/reference.png',
    '[![linked](https://img.invalid/linked.png)](https://example.com/page)',
    '| cell |\n| --- |\n| ![table](http://img.invalid/table.png) |',
    '![](HTTPS://img.invalid/upper.png)',
    '![relative](//img.invalid/relative.png)',
    '<img src="https://img.invalid/html.png">',
    '<img srcset="https://img.invalid/srcset.png 2x">',
    '<picture><source srcset="https://img.invalid/source.png"></picture>',
  ].join('\n\n');
  const requested = (container: HTMLElement) => Array.from(container.querySelectorAll('[src], [srcset]'))
    .map(element => element.getAttribute('src') ?? element.getAttribute('srcset'))
    .filter(url => url?.includes('img.invalid'));
  const load = () => screen.queryByRole('button', { name: 'Load images in this file' });

  it('requests no remote image until the reader asks, then every one', () => {
    const { container } = preview(REMOTE);
    expect(requested(container)).toEqual([]);
    expect(screen.getByText('[image: inline]')).toBeTruthy();
    expect(screen.getByText('[image: by reference]')).toBeTruthy();
    expect(screen.getByText('[image]')).toBeTruthy();
    expect(screen.getAllByRole('button')).toHaveLength(1);

    fireEvent.click(load()!);

    expect(requested(container)).toEqual([
      'https://img.invalid/inline.png',
      'https://img.invalid/reference.png',
      'https://img.invalid/linked.png',
      'http://img.invalid/table.png',
      'HTTPS://img.invalid/upper.png',
    ]);
    expect(load()).toBeNull();
    expect(mocks.openLink).not.toHaveBeenCalled();
  });

  it('loads a worktree image without a click, and only once when the reader allows the remote ones', async () => {
    mocks.blob.mockResolvedValue(new Blob());
    preview('![Local](image.png)\n\n![Remote](https://img.invalid/a.png)');
    await waitFor(() => expect(screen.getByRole('img', { name: 'Local' }).getAttribute('src')).toBe('blob:preview'));

    fireEvent.click(load()!);

    expect(screen.getByRole('img', { name: 'Remote' }).getAttribute('src')).toBe('https://img.invalid/a.png');
    expect(screen.getByRole('img', { name: 'Local' }).getAttribute('src')).toBe('blob:preview');
    expect(mocks.blob).toHaveBeenCalledTimes(1);
  });

  it('offers nothing to load in a document with no remote image', async () => {
    mocks.blob.mockResolvedValue(new Blob());
    preview('![Local](image.png)\n\n[Website](https://example.com)');
    await screen.findByRole('img', { name: 'Local' });
    expect(load()).toBeNull();
  });

  it('asks again for the next file, for the same file elsewhere, and for an image added since', () => {
    const document = '![Remote](https://img.invalid/a.png)';
    const at = (content: string, filePath: string, worktreeId = 'wt') =>
      <MarkdownFilePreview content={content} filePath={filePath} worktreeId={worktreeId} worktreePath="/repo" />;
    const { container, rerender } = render(at(document, '/repo/a.md'));
    fireEvent.click(load()!);
    expect(requested(container)).toHaveLength(1);

    rerender(at(document, '/repo/b.md'));
    expect(requested(container)).toEqual([]);
    rerender(at(document, '/repo/a.md'));
    expect(requested(container)).toEqual([]);
    fireEvent.click(load()!);
    rerender(at(document, '/repo/a.md', 'other'));
    expect(requested(container)).toEqual([]);

    rerender(at(document, '/repo/a.md'));
    fireEvent.click(load()!);
    rerender(at(`${document}\n\n![Added](https://img.invalid/added.png)`, '/repo/a.md'));
    expect(requested(container)).toEqual(['https://img.invalid/a.png']);
    expect(screen.getByText('[image: Added]')).toBeTruthy();
    fireEvent.click(load()!);
    expect(requested(container)).toHaveLength(2);
  });
});
