import type { APIRoute } from 'astro';

// Generated from the `site` value in astro.config.mjs so robots.txt, sitemap.xml and
// the canonical URL can never drift apart. Swap the domain in one place.
export const GET: APIRoute = ({ site }) => {
  const base = site ?? new URL('https://bxw-site.vercel.app');
  const body = ['User-agent: *', 'Allow: /', '', `Sitemap: ${new URL('sitemap.xml', base).href}`, ''].join('\n');
  return new Response(body, { headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
};
