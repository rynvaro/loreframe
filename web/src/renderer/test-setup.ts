import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

// React Testing Library only auto-cleans the DOM when the test
// runner provides globals; vitest runs without them here, so
// unmount after every test to keep renders isolated.
afterEach(() => {
  cleanup();
});
