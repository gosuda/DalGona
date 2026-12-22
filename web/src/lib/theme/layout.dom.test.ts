import { cleanup, render, screen } from "@testing-library/svelte";
import { createRawSnippet } from "svelte";
import { afterEach, describe, expect, test, vi } from "vitest";
import Layout from "../../routes/+layout.svelte";
import { applyTheme } from "./theme";

const original = Object.getOwnPropertyDescriptor(globalThis, "localStorage");

function blockSiteData(): void {
	Object.defineProperty(globalThis, "localStorage", {
		configurable: true,
		get() {
			throw new DOMException("site data blocked", "SecurityError");
		},
	});
}

function denyingStorage(): Storage {
	return {
		length: 0,
		clear: () => undefined,
		key: () => null,
		removeItem: () => undefined,
		getItem: vi.fn(() => {
			throw new DOMException("site data blocked", "SecurityError");
		}),
		setItem: vi.fn(() => {
			throw new DOMException("quota", "QuotaExceededError");
		}),
	};
}

afterEach(() => {
	cleanup();
	if (original) Object.defineProperty(globalThis, "localStorage", original);
	else Reflect.deleteProperty(globalThis, "localStorage");
	document.documentElement.removeAttribute("data-theme");
});

describe("blocked site data", () => {
	test("the root layout still renders and applies the auto theme", () => {
		document.documentElement.setAttribute("data-theme", "night");
		blockSiteData();
		render(Layout, {
			props: {
				children: createRawSnippet(() => ({
					render: () => "<p>thread list</p>",
				})),
			},
		});
		expect(screen.getByText("thread list")).toBeTruthy();
		expect(document.documentElement.getAttribute("data-theme")).toBe("auto");
	});

	test("applyTheme sets the theme when storage refuses writes", () => {
		applyTheme("soft-night", document, denyingStorage());
		expect(document.documentElement.getAttribute("data-theme")).toBe(
			"soft-night",
		);
	});
});
