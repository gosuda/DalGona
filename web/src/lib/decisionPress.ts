type PointerClick = Partial<PointerEvent>;

export type PressIdentity = number | "unidentified" | "implicit" | undefined;

export function pressIdentity(event: MouseEvent): PressIdentity {
	const pointer = event as PointerClick;
	const { pointerId, pointerType } = pointer;
	if (typeof pointerId === "number" && (pointerId > 0 || pointerType)) {
		return pointerId;
	}
	if (event.detail > 0) return "unidentified";
	return typeof pointerId === "number" ? undefined : "implicit";
}
