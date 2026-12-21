import { join, resolve } from "node:path";
import { svelte } from "@sveltejs/vite-plugin-svelte";

const webRoot = resolve(import.meta.dirname, "../..");
const mountDir = resolve(import.meta.dirname);

export function mountConfig(cacheDir) {
	return {
		configFile: false,
		envDir: false,
		appType: "spa",
		root: webRoot,
		cacheDir,
		plugins: [
			svelte({ compilerOptions: { runes: true } }),
			{
				name: "mounts-only",
				configureServer(server) {
					server.middlewares.use((req, res, next) => {
						const path = (req.url ?? "").split("?")[0];
						if (path === "/favicon.ico") {
							res.statusCode = 204;
							res.end("");
							return;
						}
						if (path.endsWith(".html") && !path.startsWith("/checks/mounts/")) {
							res.statusCode = 404;
							res.end("mount fixture not found");
							return;
						}
						next();
					});
				},
			},
		],
		resolve: {
			alias: [
				{ find: /^#lib\/(.*)$/, replacement: resolve(webRoot, "src/lib/$1") },
			],
		},
		server: {
			host: "127.0.0.1",
			fs: { allow: [webRoot] },
		},
		optimizeDeps: { entries: [join(mountDir, "*.ts")] },
	};
}
