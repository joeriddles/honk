import { ClockError } from "./envelope.ts";

// PlainError carries a message that is fit to show as it is.
export class PlainError extends Error {}

export const clockMessage = "The phone's clock and the Mac's clock differ. Check the time settings.";
export const needsTapMessage = "iOS needs a tap to finish. Tap Pair.";

export type Failure = { message: string; needsTap: boolean };

// explain maps any error to a plain message. It never shows raw DOMException
// text. needsTap says that the user can finish with a tap on Pair.
export function explain(e: unknown): Failure {
  const name = e instanceof Error || e instanceof DOMException ? e.name : "";
  const msg = e instanceof Error ? e.message : "";
  if (e instanceof PlainError) return { message: msg, needsTap: false };
  if (e instanceof ClockError) return { message: clockMessage, needsTap: false };
  if (name === "NotAllowedError") return { message: needsTapMessage, needsTap: true };
  if (name === "OperationError") {
    return { message: "The Mac's reply could not be read. Make a new code and try again.", needsTap: false };
  }
  if (/version|bad envelope/.test(msg)) {
    return { message: "The Mac sent a reply this honk cannot read. Update honk.", needsTap: false };
  }
  if (/timeout|no responders|503/i.test(`${name} ${msg} ${(e as { cause?: unknown })?.cause}`)) {
    return {
      message: "The Mac did not answer. Check that the pairing window is open, then try again.",
      needsTap: false,
    };
  }
  if (name === "AbortError" || name === "InvalidStateError") {
    return { message: "The phone could not subscribe to push. Try again.", needsTap: false };
  }
  return { message: "Pairing failed. Try again.", needsTap: false };
}
