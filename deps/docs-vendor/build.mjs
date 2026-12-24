import {build} from 'esbuild';
import {copyFile, mkdir} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const toolDir = path.dirname(fileURLToPath(import.meta.url));
const projectDir = path.resolve(toolDir, '../..');
const vendorDir = process.env.CAIRNBIN_VENDOR_OUTPUT || path.join(projectDir, 'src/server/static/vendor/graphiql');
const bundlePath = path.join(vendorDir, 'graphiql-vendor.js');
const workerBundles = [
  ['graphql', 'monaco-graphql/esm/graphql.worker.js'],
  ['json', 'monaco-editor/esm/vs/language/json/json.worker.js'],
  ['editor', 'monaco-editor/esm/vs/editor/editor.worker.js']
];

await mkdir(vendorDir, {recursive: true});
await build({
  entryPoints: [path.join(toolDir, 'src/graphiql-entry.js')],
  bundle: true,
  minify: true,
  format: 'iife',
  platform: 'browser',
  target: ['es2020'],
  loader: {'.css': 'empty'},
  legalComments: 'external',
  outfile: bundlePath
});
for (const [workerName, entryPoint] of workerBundles) {
  await build({
    entryPoints: [path.join(toolDir, 'node_modules', entryPoint)],
    bundle: true,
    minify: true,
    format: 'iife',
    platform: 'browser',
    target: ['es2020'],
    legalComments: 'external',
    outfile: path.join(vendorDir, `graphiql-${workerName}-worker.js`)
  });
}
await copyFile(path.join(toolDir, 'node_modules/graphiql/dist/graphiql.css'), path.join(vendorDir, 'graphiql.css'));
