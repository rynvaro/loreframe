import { expect, it, vi } from "vitest";
import { freezeCreatePlaySession } from "../api";
import { createDepartureConsent, type SessionDeparture } from "./departure-consent";

it("keeps consent scoped to unchanged requests and sessions when a departure is rechecked", () => {
  const pending = freezeCreatePlaySession("work", "revision");
  const running = {};
  let live: SessionDeparture = { requests: [pending], sessions: [running] };
  const prompt = vi.fn(() => true);
  const consent = createDepartureConsent(() => live, prompt);
  expect(consent.confirm()).toBe(true);
  expect(prompt).toHaveBeenCalledExactlyOnceWith(true);

  live = { requests: [pending], sessions: [running] };
  expect(consent.coversCurrent()).toBe(true);
  expect(consent.confirm()).toBe(true);
  expect(prompt).toHaveBeenCalledTimes(1);

  // Similar data is not the originally approved request/session identity.
  live = { requests: [{ ...pending }], sessions: [running] };
  expect(consent.coversCurrent()).toBe(false);
  expect(consent.confirm()).toBe(true);
  expect(prompt).toHaveBeenCalledTimes(2);

  live = { requests: [], sessions: [{}] };
  expect(consent.coversCurrent()).toBe(false);
  prompt.mockReturnValueOnce(false);
  expect(consent.confirm()).toBe(false);
  expect(consent.coversCurrent()).toBe(false);
});
