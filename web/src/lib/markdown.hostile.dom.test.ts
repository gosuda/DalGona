import { runInNewContext } from "node:vm";
import { Lexer } from "marked";
import { describe, expect, test, vi } from "vitest";
import { createStreamingMarkdown, renderMarkdown } from "#lib/markdown.ts";

const ALLOWED_TAGS = new Set([
	"P",
	"BR",
	"HR",
	"H3",
	"H4",
	"H5",
	"H6",
	"STRONG",
	"EM",
	"DEL",
	"CODE",
	"PRE",
	"BLOCKQUOTE",
	"UL",
	"OL",
	"LI",
	"A",
	"TABLE",
	"THEAD",
	"TBODY",
	"TR",
	"TH",
	"TD",
	"SPAN",
]);
const ALLOWED_ATTRS = new Set([
	"href",
	"title",
	"class",
	"start",
	"align",
	"rel",
	"target",
]);

function dom(html: string): HTMLElement {
	const root = document.createElement("div");
	root.innerHTML = html;
	return root;
}

function assertInert(root: HTMLElement): void {
	for (const el of Array.from(root.querySelectorAll("*"))) {
		expect(ALLOWED_TAGS.has(el.tagName), `tag ${el.tagName}`).toBe(true);
		for (const attr of Array.from(el.attributes)) {
			expect(ALLOWED_ATTRS.has(attr.name), `attr ${attr.name}`).toBe(true);
		}
	}
	for (const a of Array.from(root.querySelectorAll("a"))) {
		if (a.hasAttribute("href")) {
			expect(a.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
		}
		expect(a.getAttribute("target")).toBe("_blank");
		expect(a.getAttribute("rel")).toBe("noopener noreferrer nofollow");
	}
}

function render(source: string): HTMLElement {
	const root = dom(renderMarkdown(source));
	assertInert(root);
	return root;
}

const hostileLinks = [
	"javascript:alert(1)",
	"JaVaScRiPt:alert(1)",
	" javascript:alert(1)",
	"java\tscript:alert(1)",
	"java&#x0A;script:alert(1)",
	"&#106;avascript:alert(1)",
	"data:text/html,<script>alert(1)</script>",
	"vbscript:msgbox(1)",
	"//evil.example",
	"\u0001javascript:alert(1)",
	"file:///etc/passwd",
	"blob:https://x/y",
];

describe("hostile links", () => {
	test.each(hostileLinks)(
		"inline link %j never becomes an executable href",
		(href) => {
			const root = render(
				`[click](<${href}>) and [ref][r]\n\n[r]: ${href}\n\n<${href}>`,
			);
			for (const a of Array.from(root.querySelectorAll("a"))) {
				expect(a.getAttribute("href")).toMatch(/^(https?:|mailto:)/i);
			}
		},
	);

	test("quote in href cannot break out into an attribute", () => {
		const root = render(
			'[x](https://a.example/" onmouseover="alert(1) "t" onclick="x")',
		);
		expect(root.querySelector("[onmouseover], [onclick]")).toBeNull();
	});

	test("quote in title cannot break out into an attribute", () => {
		const root = render(
			'[x](https://a.example "t\\" onmouseover=\\"alert(1)")',
		);
		expect(root.querySelector("[onmouseover]")).toBeNull();
	});
});

describe("hostile raw html", () => {
	const payloads = [
		"<script>alert(1)</script>",
		"<img src=x onerror=alert(1)>",
		"<svg><script>alert(1)</script></svg>",
		"<svg onload=alert(1)>",
		"<style>*{background:url(javascript:alert(1))}</style>",
		'<p style="background:url(//e)">x</p>',
		"<iframe src=javascript:alert(1)></iframe>",
		"<a href=javascript:alert(1)>x</a>",
		"<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>",
		'<noscript><p title="</noscript><img src=x onerror=alert(1)>">',
		"<form action=javascript:alert(1)><button>x</button></form>",
		"<base href=javascript:alert(1)>",
		"<meta http-equiv=refresh content='0;url=javascript:alert(1)'>",
		"<object data=javascript:alert(1)>",
		"<details open ontoggle=alert(1)>",
		"<!--><script>alert(1)</script>-->",
		"<![CDATA[<script>alert(1)</script>]]>",
		"<p/onclick=alert(1)>x",
	];
	test.each(payloads)("payload %j yields no active node", (payload) => {
		for (const wrap of [
			payload,
			`> ${payload}`,
			`- ${payload}`,
			`| a |\n|---|\n| ${payload} |`,
			`**${payload}**`,
			`\`\`\`html\n${payload}\n\`\`\``,
		]) {
			render(wrap);
		}
	});

	test("code fence language cannot inject attributes or classes", () => {
		const root = render(
			'```x" onmouseover="alert(1) language-"><script>alert(1)</script>\ncode\n```',
		);
		expect(root.querySelector("script, [onmouseover]")).toBeNull();
		for (const el of Array.from(root.querySelectorAll("[class]"))) {
			for (const name of (el.getAttribute("class") ?? "").split(/\s+/)) {
				expect(name).toMatch(
					/^(hljs(-[a-z]+)*|language-[a-z0-9+#-]+|md-image|diagram(-rendered|-error|-pending)?)$/,
				);
			}
		}
	});

	test("image syntax never produces an img element", () => {
		const root = render(
			'![x" onerror="alert(1)](https://e.example/a.png "t")\n\n![a](javascript:alert(1))',
		);
		expect(root.querySelector("img")).toBeNull();
	});

	test("rendered text keeps hostile html visible as text", () => {
		const root = render("<script>alert(1)</script>");
		expect(root.textContent).toContain("alert(1)");
	});
});

describe("hostile unicode and control bytes", () => {
	const samples = [
		"\u202e<script>alert(1)</script>\u202c",
		"\ud800 lone surrogate [a](javascript:alert(1))",
		"\u0000<img src=x onerror=alert(1)>",
		"a\u200b<\u200bscript>alert(1)</script>",
		`e${"\u0301".repeat(20000)}<script>alert(1)</script>`,
		"\u001b[31m<img src=x onerror=alert(1)>\u001b[0m",
		"\ufeff[x](\u2028javascript:alert(1))",
	];
	test.each(samples)("sample %#", (s) => {
		render(s);
		render(`# ${s}\n\n> ${s}\n\n1. ${s}`);
	});
});

function xorshift(seed: number): () => number {
	let x = seed;
	return () => {
		x ^= x << 13;
		x ^= x >>> 17;
		x ^= x << 5;
		return (x >>> 0) / 4294967296;
	};
}

describe("generated soup", () => {
	const atoms = [
		"<",
		">",
		"<script>",
		"</script>",
		"<img src=x onerror=a()>",
		"[",
		"]",
		"(",
		")",
		"](javascript:a())",
		"](https://ok.example)",
		"`",
		"```",
		"~~~",
		"*",
		"**",
		"_",
		"#",
		"> ",
		"- ",
		"1. ",
		"|",
		"---",
		"\n",
		"\n\n",
		"&lt;",
		"&#60;",
		'"',
		"'",
		" onload=",
		"<svg>",
		"<style>",
		'<a href="javascript:x">',
		"![",
		"<!--",
		"-->",
		"\\",
	];
	const rnd = xorshift(0x9e3779b9);
	for (let i = 0; i < 400; i += 1) {
		let source = "";
		const n = 5 + Math.floor(rnd() * 60);
		for (let j = 0; j < n; j += 1)
			source += atoms[Math.floor(rnd() * atoms.length)];
		const cut = Math.floor(rnd() * source.length);
		test(`random concatenations stay inert: case ${i}, split ${cut}`, () => {
			render(source);
			const streaming = createStreamingMarkdown();
			expect(render("# Test").querySelector("h3")?.textContent).toBe("Test");
			assertInert(dom(streaming.render(source.slice(0, cut), true)));
			assertInert(dom(streaming.render(source, false)));
		});
	}
});

const hangGuardMs = 60_000;

describe("bounded rendering time", { timeout: 3 * hangGuardMs }, () => {
	function chars(calls: readonly (readonly unknown[])[]): number {
		return calls.reduce((total, [input]) => total + String(input).length, 0);
	}
	function guarded(name: string, run: () => void): void {
		try {
			runInNewContext("run()", { run }, { timeout: hangGuardMs });
		} catch (error) {
			const { code } = error as NodeJS.ErrnoException;
			if (code !== "ERR_SCRIPT_EXECUTION_TIMEOUT") throw error;
			throw new Error(`${name}: passed the ${hangGuardMs} ms hang guard`, {
				cause: error,
			});
		}
	}
	function work(name: string, render: () => void) {
		renderMarkdown("warm");
		const original = RegExp.prototype.exec;
		let execs = 0;
		let scanned = 0;
		RegExp.prototype.exec = function (this: RegExp, input: string) {
			execs += 1;
			scanned += input.length;
			return original.call(this, input);
		};
		const lex = vi.spyOn(Lexer.prototype, "lex");
		const parse = vi.spyOn(DOMParser.prototype, "parseFromString");
		try {
			guarded(name, render);
			return {
				execs,
				scanned,
				lexed: chars(lex.mock.calls),
				parsed: chars(parse.mock.calls),
			};
		} finally {
			RegExp.prototype.exec = original;
			lex.mockRestore();
			parse.mockRestore();
		}
	}
	function cpuTime(name: string, run: () => void, samples: number): number[] {
		const times: number[] = [];
		for (let i = 0; i < samples; i += 1) {
			const start = process.threadCpuUsage();
			guarded(name, run);
			const used = process.threadCpuUsage(start);
			times.push(used.user + used.system);
		}
		return times.sort((a, b) => a - b);
	}
	function median(times: readonly number[]): number {
		const sorted = times.toSorted((a, b) => a - b);
		const middle = Math.floor(sorted.length / 2);
		return sorted.length % 2 === 1
			? (sorted[middle] ?? 0)
			: ((sorted[middle - 1] ?? 0) + (sorted[middle] ?? 0)) / 2;
	}
	function fullInputMs(
		name: string,
		run: () => void,
		budgetMs: number,
	): number {
		const [once = 0] = cpuTime(name, run, 1);
		if (once <= budgetMs * 500) return once / 1000;
		return median(cpuTime(name, run, 3)) / 1000;
	}
	function growsLikeInput(
		name: string,
		small: () => void,
		large: () => void,
		limit: number,
	): number {
		small();
		large();
		const repeat = (fn: () => void, count: number) => () => {
			for (let i = 0; i < count; i += 1) fn();
		};
		const probe = Math.max(median(cpuTime(name, repeat(small, 8), 3)), 1_000);
		const target = 30_000;
		const scale = Math.round(Math.log2((target * 8) / probe));
		const batch = 2 ** Math.min(20, Math.max(0, scale));
		const round = () =>
			[
				cpuTime(name, repeat(small, batch), 3),
				cpuTime(name, repeat(large, batch), 3),
			] as const;
		const first = round();
		const firstShort = median(first[0]);
		expect(firstShort, `${name}: quarter-input CPU time in us`).toBeGreaterThan(
			0,
		);
		const firstLong = median(first[1]);
		if (firstLong / firstShort <= limit * 0.75) return firstLong / batch / 1000;
		const second = round();
		const short = median([...first[0], ...second[0]]);
		const long = median([...first[1], ...second[1]]);
		expect(
			long / short,
			`${name}: CPU ratio for 4 times the input`,
		).toBeLessThanOrEqual(limit);
		return long / batch / 1000;
	}
	const tokenWork = ["execs", "lexed", "parsed"] as const;
	const scanWork = [...tokenWork, "scanned"] as const;
	function growth(stretch: number): number {
		return 2 * Math.max(4, Math.ceil(stretch));
	}
	interface LinearCase {
		readonly name: string;
		readonly build: (size: number) => string;
		readonly size: number;
		readonly counters: readonly (typeof scanWork)[number][];
		readonly render?: (source: string) => string[];
		readonly timing?: number;
		readonly budgetMs?: number;
	}
	function linear({
		name,
		build,
		size,
		counters,
		render = (source: string) => [renderMarkdown(source)],
		timing = size,
		budgetMs = 3000,
	}: LinearCase): void {
		const [small, large] = [size / 4, size].map((length) => {
			const source = build(length);
			let html: string[] = [];
			const counts = work(name, () => {
				html = render(source);
			});
			for (const fragment of html) assertInert(dom(fragment));
			return counts;
		});
		expect(
			small?.execs,
			`${name}: parser calls at quarter input`,
		).toBeGreaterThan(0);
		for (const counter of counters) {
			expect(
				large?.[counter],
				`${name}: ${counter} at full input`,
			).toBeLessThanOrEqual(5 * (small?.[counter] ?? 0));
		}
		const fullSource = build(size);
		const budget = `${name}: full-input CPU ms`;
		if (timing !== size) {
			const fullMs = fullInputMs(name, () => render(fullSource), budgetMs);
			expect(fullMs, budget).toBeLessThanOrEqual(budgetMs);
		}
		const smallSource = build(timing / 4);
		const largeSource = build(timing);
		const largeMs = growsLikeInput(
			name,
			() => {
				render(smallSource);
			},
			() => {
				render(largeSource);
			},
			growth(largeSource.length / smallSource.length),
		);
		if (timing === size) expect(largeMs, budget).toBeLessThanOrEqual(budgetMs);
	}
	test("parser failures show literal text and do not poison the stream", () => {
		const stream = createStreamingMarkdown();
		const source = "<img src=x> & **text**";
		const lex = vi.spyOn(Lexer.prototype, "lex").mockImplementation(() => {
			throw new RangeError("parser exhausted");
		});
		try {
			for (const html of [
				renderMarkdown(source),
				stream.render(source, true),
			]) {
				const root = dom(html);
				assertInert(root);
				expect(root.textContent).toBe(source);
			}
		} finally {
			lex.mockRestore();
		}
		expect(stream.render("**next**", false)).toContain("<strong>next</strong>");
	});
	const blockquote = (depth: number) => `${"> ".repeat(depth)}x`;
	test("moderate blockquote nesting", () =>
		linear({
			name: "moderate blockquote nesting",
			build: blockquote,
			size: 200,
			counters: scanWork,
			timing: 20_000,
		}));
	test("deep blockquote nesting must not throw RangeError", () =>
		linear({
			name: "deep blockquote nesting",
			build: blockquote,
			size: 5000,
			counters: scanWork,
			timing: 20_000,
		}));
	test("unclosed raw block leaves no foreign element after sanitising", () => {
		const html = renderMarkdown(
			"[|**<svg><<script>#<`></script>&#60;---</script>\n`<img src=x onerror=a()>)''|<svg><sv",
		);
		assertInert(dom(html));
		expect(dom(html).textContent).toContain("<sv");
	});
	test("only the over-nested block loses formatting", () => {
		const bad = `${"> ".repeat(33)}tail`;
		const source = `**before**\n\n${bad}\n\n**after**`;
		for (const html of [
			renderMarkdown(source),
			createStreamingMarkdown().render(source, true),
		]) {
			const root = dom(html);
			expect(root.querySelector("pre")?.textContent).toBe(bad);
			expect(
				Array.from(root.querySelectorAll("strong"), (node) => node.textContent),
			).toEqual(["before", "after"]);
		}
	});
	test("fallback preserves fenced neighbors at every stream split", () => {
		const code = "const a = 1;\n\n**literal**";
		const fence = `\`\`\`js\n${code}\n\`\`\``;
		const bad = `${">".repeat(33)}tail`;
		for (const source of [
			`${fence}\n\n${bad}`,
			`${fence}\r\n\r\n${">\t".repeat(16)}> tail\r\n\r\n**after**`,
			`${bad}\n \t\n${fence}`,
			`**start**\n${bad}\nlazy\n\n${fence}`,
		]) {
			const html = renderMarkdown(source);
			expect(dom(html).querySelector("code.language-js")?.textContent).toBe(
				code,
			);
			expect(html).toContain(renderMarkdown(fence));
			for (let cut = 0; cut <= source.length; cut++) {
				const stream = createStreamingMarkdown();
				stream.render(source.slice(0, cut), true);
				expect(stream.render(source, true), `cut ${cut}`).toBe(html);
				expect(stream.render(source, false)).toBe(html);
			}
		}
	});
	test("marker whitespace counts through lazy continuations at levels 32 and 33", () => {
		const attacks = [`${">\t".repeat(16)}> tail`, `   ${">".repeat(32)} tail`];
		for (const marker of [">", "-", "+", "*", "1.", "999999999)"]) {
			for (const prefix of [
				`${marker}\t`.repeat(10),
				`${marker}  `.repeat(15),
			]) {
				const safe = `${prefix}>> tail`;
				expect(dom(renderMarkdown(safe)).querySelector("pre")).toBeNull();
				attacks.push(`${prefix}>>> tail\nlazy`);
			}
		}
		for (const source of attacks) {
			for (const html of [
				renderMarkdown(source),
				createStreamingMarkdown().render(source, true),
			]) {
				expect(dom(html).querySelector("pre")?.textContent).toBe(source);
			}
		}
	});
	test("code contents cannot trigger nesting fallback", () => {
		const bad = `${">".repeat(33)}tail`;
		for (const source of [
			`~~~~\n~~~\n${bad}\n~~~~`,
			`\`\`\`\n\n${bad}`,
			`    ${bad}`,
			`\t${bad}`,
			`> \`\`\`\n> ${bad}\n> \`\`\``,
			`- ~~~\n  ${bad}\n  ~~~`,
			`>     ${bad}`,
		]) {
			for (const html of [
				renderMarkdown(source),
				createStreamingMarkdown().render(source, true),
			]) {
				expect(dom(html).querySelector("pre code")?.textContent).toContain(bad);
			}
		}
	});
	test("deep list nesting", () => {
		const list = (depth: number) => {
			let s = "";
			for (let i = 0; i < depth; i += 1) s += `${"  ".repeat(i)}- x\n`;
			return s;
		};
		linear({
			name: "deep list nesting",
			build: list,
			size: 300,
			counters: tokenWork,
		});
		const s = list(300);
		expect(dom(renderMarkdown(s)).textContent === s).toBe(true);
	});
	test.each([">", "- ", "1. ", "> - "])(
		"preserves excessive %s nesting in linear time",
		(marker) => {
			const stream = createStreamingMarkdown();
			const nested = (depth: number) => `${marker.repeat(depth)}<b>&tail`;
			const renderAll = (source: string) => [
				renderMarkdown(source),
				stream.render(source, true),
				stream.render(source, false),
			];
			for (const depth of [33, 100, 500, 2000, 5000, 20000]) {
				const source = nested(depth);
				for (const fragment of renderAll(source)) {
					const root = dom(fragment);
					assertInert(root);
					expect(root.textContent === source).toBe(true);
				}
			}
			linear({
				name: `excessive ${marker} nesting`,
				build: nested,
				size: 20000,
				counters: scanWork,
				render: renderAll,
				timing: 80_000,
				budgetMs: 250 + nested(20000).length / 100,
			});
		},
	);
	test("deep emphasis and bracket nesting", () => {
		linear({
			name: "deep *a emphasis",
			build: (n) => "*a ".repeat(n),
			size: 20000,
			counters: tokenWork,
			timing: 5000,
		});
		linear({
			name: "deep bracket nesting",
			build: (n) => `${"[".repeat(n)}x${"]".repeat(n)}`,
			size: 20000,
			counters: tokenWork,
			timing: 5000,
		});
		linear({
			name: "unclosed [a]( links",
			build: (n) => "[a](".repeat(n),
			size: 5000,
			counters: tokenWork,
		});
		linear({
			name: "deep _a emphasis",
			build: (n) => "_a ".repeat(n),
			size: 20000,
			counters: tokenWork,
			timing: 5000,
		});
	});
	test("very long single line", () =>
		linear({
			name: "very long single line",
			build: (n) => "a".repeat(n),
			size: 2_000_000,
			counters: scanWork,
			timing: 400_000,
		}));
	test("long unterminated constructs", () => {
		const size = 500_000;
		const timing = 150_000;
		linear({
			name: "unterminated backtick",
			build: (n) => `\`${"a".repeat(n)}`,
			size,
			counters: scanWork,
			timing,
		});
		linear({
			name: "unterminated angle bracket",
			build: (n) => `<${"a".repeat(n)}`,
			size,
			counters: scanWork,
			timing,
		});
		linear({
			name: "unterminated bracket",
			build: (n) => `[${"a".repeat(n)}`,
			size,
			counters: scanWork,
			timing,
		});
		linear({
			name: "repeated HTML comment open",
			build: (n) => "<!--".repeat(n),
			size: 50000,
			counters: scanWork,
		});
	});
	test("wide table", () => {
		const table = (cols: number) =>
			`${"|a".repeat(cols)}|\n${"|-".repeat(cols)}|\n${"|b".repeat(cols)}|`;
		linear({
			name: "wide table",
			build: table,
			size: 2000,
			counters: tokenWork,
			timing: 250,
		});
	});
	test("many reference definitions", () => {
		const references = (count: number) => {
			let s = "";
			for (let i = 0; i < count; i += 1)
				s += `[r${i}]: https://e.example/${i}\n`;
			return `${s}[r5]`;
		};
		linear({
			name: "many reference definitions",
			build: references,
			size: 20000,
			counters: tokenWork,
			timing: 5000,
		});
	});
	test("streaming repeated growth stays bounded", () => {
		const streamBlocks = (
			blocks: number,
			inspect: (html: string, index: number) => void,
		) => {
			const streaming = createStreamingMarkdown();
			let text = "";
			for (let i = 0; i < blocks; i += 1) {
				text += `line ${i} with **bold** and [l](https://e.example)\n\n`;
				inspect(streaming.render(text, true), i);
			}
			return text.length;
		};
		for (const blocks of [100, 400]) {
			let length = 0;
			const { lexed, parsed } = work(`streaming ${blocks} blocks`, () => {
				length = streamBlocks(blocks, (html, index) => {
					if (index % 50 === 0) assertInert(dom(html));
				});
			});
			for (const [counter, count] of [
				["lexed", lexed],
				["sanitized", parsed],
			] as const) {
				expect(
					count,
					`streaming ${blocks} blocks: ${counter} bytes`,
				).toBeGreaterThan(length);
				expect(
					count,
					`streaming ${blocks} blocks: ${counter} bytes`,
				).toBeLessThan(length * 5);
			}
		}
		const fullMs = fullInputMs(
			"streaming repeated growth",
			() => {
				streamBlocks(400, () => {});
			},
			3000,
		);
		expect(
			fullMs,
			"streaming repeated growth: 400-block CPU ms",
		).toBeLessThanOrEqual(3000);
	});
});
