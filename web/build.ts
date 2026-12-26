import { cp, mkdir, rm } from 'node:fs/promises';
import { promisify } from 'node:util';
import { brotliCompress, constants, gzip } from 'node:zlib';
import tailwind from 'bun-plugin-tailwind';

const outdir = 'dist';
await rm(outdir, { recursive: true, force: true });
await mkdir(outdir);
// Go's embed directive needs at least one file in dist.
await Bun.write(`${outdir}/.gitkeep`, '');

await Bun.build({
  entrypoints: ['index.html'],
  outdir,
  target: 'browser',
  publicPath: '/',
  minify: true,
  splitting: true,
  define: { 'process.env.NODE_ENV': JSON.stringify('production') },
  naming: {
    entry: '[name].[ext]',
    chunk: 'assets/[name]-[hash].[ext]',
    asset: 'assets/[name]-[hash].[ext]',
  },
  // Self-hosted fonts are served from public/ as they are.
  external: ['/fonts/*'],
  plugins: [tailwind],
});

await cp('public', outdir, { recursive: true });

const html = await Bun.file(`${outdir}/index.html`).text();
await Bun.write(
  `${outdir}/index.html`,
  html.replace(/href="[^"]*manifest[^"]*"/g, 'href="/manifest.webmanifest"'),
);

for (const icon of ['favicon.svg', 'apple-touch-icon.png']) {
  await cp(icon, `${outdir}/${icon}`);
}

// Compressed once here, so the server never compresses these per request. It
// serves name.br or name.gz to clients that accept it (internal/server/webapp.go).
const files = new Bun.Glob('**/*.{js,css,html,svg,webmanifest}');
await Promise.all(
  (await Array.fromAsync(files.scan(outdir))).map(async (name) => {
    const data = await Bun.file(`${outdir}/${name}`).bytes();
    if (data.length < 1024) return;
    const variants = {
      br: await promisify(brotliCompress)(data, {
        params: { [constants.BROTLI_PARAM_SIZE_HINT]: data.length },
      }),
      gz: await promisify(gzip)(data, { level: 9 }),
    };
    for (const [ext, small] of Object.entries(variants))
      if (small.length < data.length * 0.9)
        await Bun.write(`${outdir}/${name}.${ext}`, small);
  }),
);
