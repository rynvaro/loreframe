import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import App from "./App";
import { APPEARANCE_STORAGE_KEY } from "./renderer/theme";

describe("demo app", () => {
  it("switches fixtures, appearance and reports activation", async () => {
    const user = userEvent.setup();
    render(<App />);
    expect(screen.getByText("Messages")).toBeInTheDocument();

    await user.selectOptions(
      screen.getByLabelText("Fixture:"),
      "shop",
    );
    expect(screen.getByText("Bookshop")).toBeInTheDocument();

    await user.selectOptions(
      screen.getByLabelText("Appearance:"),
      "dark",
    );
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
    expect(window.localStorage.getItem(APPEARANCE_STORAGE_KEY)).toBe("dark");
    expect(screen.getByText("dark", { selector: "strong" })).toBeInTheDocument();

    await user.selectOptions(
      screen.getByLabelText("Fixture:"),
      "chat",
    );
    await user.click(screen.getByRole("button", { name: "Visit the shop" }));
    expect(screen.getByText("visit")).toBeInTheDocument();
  });
});
