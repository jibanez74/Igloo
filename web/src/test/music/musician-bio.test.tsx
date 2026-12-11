import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import MusicianBio from "@/components/music/MusicianBio";

const BIO = "First paragraph of a long biography.\n\nSecond paragraph.";

// jsdom lays nothing out, so the text's heights are stubbed: a clamped text
// that overflows is taller inside than its four visible lines.
function stubHeights({ scroll, client }: { scroll: number; client: number }) {
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(scroll);
  vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(client);
}

describe("MusicianBio", () => {
  it("clamps a long biography to four lines behind a Show more button", async () => {
    stubHeights({ scroll: 240, client: 96 });
    const user = userEvent.setup();
    render(<MusicianBio text={BIO} />);

    const text = document.querySelector('[data-slot="musician-bio"]');
    expect(text).toHaveTextContent("First paragraph of a long biography. Second paragraph.");
    expect(text).toHaveClass("line-clamp-4", "whitespace-pre-line");
    const toggle = screen.getByRole("button", { name: "Show more" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveAttribute("aria-controls", text?.id);

    await user.click(toggle);
    expect(text).not.toHaveClass("line-clamp-4");
    // Expanded, the text no longer overflows, and the button stays to fold it.
    expect(screen.getByRole("button", { name: "Show less" })).toHaveAttribute("aria-expanded", "true");

    await user.click(screen.getByRole("button", { name: "Show less" }));
    expect(text).toHaveClass("line-clamp-4");
    expect(screen.getByRole("button", { name: "Show more" })).toBeInTheDocument();
  });

  // A browser rounds the two heights apart by up to a pixel for text that fits.
  it.each([
    ["exactly", 72],
    ["within a pixel of rounding", 73],
  ])("offers no button for a biography that fits %s", (_case, scroll) => {
    stubHeights({ scroll, client: 72 });
    render(<MusicianBio text="Short." />);

    expect(screen.getByText("Short.")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
