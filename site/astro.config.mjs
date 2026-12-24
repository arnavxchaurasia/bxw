// @ts-check
import { defineConfig } from 'astro/config';

// Swap SITE_URL / the repo in src/data/site.ts when deploying to a custom domain.
export default defineConfig({
  site: 'https://bxw-site.vercel.app',
  output: 'static',
  compressHTML: true,
  build: {
    inlineStylesheets: 'always',
  },
  devToolbar: { enabled: false },
});
