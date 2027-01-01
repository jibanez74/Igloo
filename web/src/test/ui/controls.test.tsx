import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { Checkbox } from "@/components/ui/checkbox";
import { NativeSelect } from "@/components/ui/native-select";
import { RadioCard } from "@/components/ui/radio-card";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { BUSY_CONTROL_CLASS } from "@/lib/constants";
import { expectNoClass } from "../helpers/dom";

describe("Switch", () => {
  it("is a switch that reports the opposite of its state when clicked", () => {
    const onCheckedChange = vi.fn();
    const { rerender } = render(
      <Switch checked={false} onCheckedChange={onCheckedChange} aria-label="Autoplay" />,
    );

    const toggle = screen.getByRole("switch", { name: "Autoplay" });
    expect(toggle).toHaveAttribute("aria-checked", "false");
    expect(toggle).toHaveAttribute("data-state", "unchecked");
    expect(toggle).toHaveAttribute("type", "button");

    fireEvent.click(toggle);
    expect(onCheckedChange).toHaveBeenLastCalledWith(true);

    rerender(<Switch checked onCheckedChange={onCheckedChange} aria-label="Autoplay" />);
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(toggle).toHaveAttribute("data-state", "checked");

    fireEvent.click(toggle);
    expect(onCheckedChange).toHaveBeenLastCalledWith(false);
  });

  it("fills its track when on and keeps a mid grey when off", () => {
    render(
      <>
        <Switch checked onCheckedChange={vi.fn()} aria-label="On" />
        <Switch checked={false} onCheckedChange={vi.fn()} aria-label="Off" />
      </>,
    );

    const on = screen.getByRole("switch", { name: "On" });
    expect(on).toHaveClass("border-primary", "bg-primary");
    expect(on.firstElementChild).toHaveClass("translate-x-5");

    const off = screen.getByRole("switch", { name: "Off" });
    expect(off).toHaveClass("border-border", "bg-muted-foreground/25");
    expectNoClass(off, "bg-primary", "border-primary");
    expect(off.firstElementChild).toHaveClass("translate-x-1");
  });

  it("paints its thumb in a system color in forced colors, which would hide it", () => {
    render(<Switch checked onCheckedChange={vi.fn()} aria-label="Autoplay" />);

    expect(screen.getByRole("switch").firstElementChild).toHaveClass(
      "bg-white",
      "forced-colors:bg-[ButtonText]",
    );
  });

  it("does nothing when disabled", () => {
    const onCheckedChange = vi.fn();
    render(
      <Switch checked={false} onCheckedChange={onCheckedChange} disabled aria-label="Autoplay" />,
    );

    const toggle = screen.getByRole("switch", { name: "Autoplay" });
    expect(toggle).toBeDisabled();
    fireEvent.click(toggle);
    expect(onCheckedChange).not.toHaveBeenCalled();
  });

  it("stays focusable while busy, and shows it", () => {
    const { rerender } = render(
      <Switch checked onCheckedChange={vi.fn()} busy aria-label="Autoplay" />,
    );

    const toggle = screen.getByRole("switch", { name: "Autoplay" });
    expect(toggle).toBeEnabled();
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    expect(toggle).toHaveClass(...BUSY_CONTROL_CLASS.split(" "));
    toggle.focus();
    expect(toggle).toHaveFocus();

    rerender(<Switch checked onCheckedChange={vi.fn()} aria-label="Autoplay" />);
    expect(toggle).not.toHaveAttribute("aria-disabled");
    expectNoClass(toggle, ...BUSY_CONTROL_CLASS.split(" "));
  });

  it("keeps busy when a caller also passes aria-disabled", () => {
    const { rerender } = render(
      <Switch
        checked
        onCheckedChange={vi.fn()}
        busy
        aria-disabled={false}
        aria-label="Autoplay"
      />,
    );

    const toggle = screen.getByRole("switch", { name: "Autoplay" });
    expect(toggle).toHaveAttribute("aria-disabled", "true");

    rerender(
      <Switch checked onCheckedChange={vi.fn()} aria-disabled aria-label="Autoplay" />,
    );
    expect(toggle).toHaveAttribute("aria-disabled", "true");
    expectNoClass(toggle, ...BUSY_CONTROL_CLASS.split(" "));
  });

  it("takes layout classes and a ref's worth of button props", () => {
    render(
      <Switch
        checked
        onCheckedChange={vi.fn()}
        aria-labelledby="label"
        aria-describedby="help"
        className="mt-1"
      />,
    );

    const toggle = screen.getByRole("switch");
    expect(toggle).toHaveClass("mt-1", "h-6", "w-11");
    expect(toggle).toHaveAttribute("aria-labelledby", "label");
    expect(toggle).toHaveAttribute("aria-describedby", "help");
  });
});

describe("Skeleton", () => {
  it("is a muted box with a small radius, no role and no pulse", () => {
    render(<Skeleton data-testid="box" className="h-4 w-24" />);

    const box = screen.getByTestId("box");
    expect(box).toHaveClass("rounded-sm", "bg-muted", "h-4", "w-24");
    expect(box).not.toHaveAttribute("role");
    expectNoClass(box, "animate-pulse");
  });

  it("pulses on request, and stops under reduced motion", () => {
    render(<Skeleton pulse data-testid="box" />);

    expect(screen.getByTestId("box")).toHaveClass(
      "animate-pulse",
      "motion-reduce:animate-none",
    );
  });

  it.each(["rounded-full", "rounded-lg", "rounded-none"])(
    "takes %s in place of its own radius",
    (radius) => {
      render(<Skeleton data-testid="box" className={radius} />);

      const box = screen.getByTestId("box");
      expect(box).toHaveClass(radius);
      expect(box).not.toHaveClass("rounded-sm");
    },
  );
});

describe("RadioCard", () => {
  function renderCards(onChange = vi.fn()) {
    render(
      <ul>
        <RadioCard as="li" id="a" name="match" checked onChange={onChange}>
          Signal Fire (2024)
        </RadioCard>
        <RadioCard
          as="li"
          id="b"
          name="match"
          checked={false}
          onChange={onChange}
          aria-describedby="b-meta"
          footer={<p id="b-meta">Already in your library</p>}
        >
          Signal Fire (1998)
        </RadioCard>
      </ul>,
    );
    return onChange;
  }

  it("is a native radio named by the card's content", () => {
    renderCards();

    const picked = screen.getByRole("radio", { name: "Signal Fire (2024)" });
    const other = screen.getByRole("radio", { name: "Signal Fire (1998)" });
    expect(picked).toBeChecked();
    expect(other).not.toBeChecked();
    expect(picked).toHaveAttribute("name", "match");
    expect(picked).toHaveAttribute("aria-labelledby", "a-label");
    // Kept in the tree, out of sight, so the browser's arrow keys work.
    expect(picked).toHaveClass("peer", "sr-only");
  });

  it("draws its focus inside the card, which clips what is outside", () => {
    renderCards();

    const [card] = screen.getAllByRole("listitem");
    expect(card).toHaveClass("overflow-hidden");
    expect(card.querySelector("label")).toHaveClass(
      "peer-focus-visible:ring-[3px]",
      "peer-focus-visible:ring-inset",
      "peer-focus-visible:outline-hidden",
      "peer-focus-visible:-outline-offset-3",
    );
  });

  it("keeps its focus clear of the border, which shows the pick", () => {
    renderCards();

    for (const card of screen.getAllByRole("listitem")) {
      const label = card.querySelector("label");
      // The same 8px to the content as a padding alone.
      expect(label).toHaveClass("m-0.5", "p-1.5");
      expectNoClass(label, "mb-1");
      // A click in the margin still lands on the label, whose content stays on top.
      expect(label).toHaveClass(
        "relative",
        "isolate",
        "after:absolute",
        "after:-inset-0.5",
        "after:-z-10",
      );
    }
  });

  it("rings at full strength, because the shared half strength fades into the card", () => {
    renderCards();

    for (const card of screen.getAllByRole("listitem")) {
      const label = card.querySelector("label");
      expect(label).toHaveClass("peer-focus-visible:ring-primary");
      expectNoClass(label, "peer-focus-visible:ring-ring/50");
    }
  });

  it("frames the picked card in forced colors, which replace its border and tint", () => {
    renderCards();

    const frame = [
      "forced-colors:outline-3",
      "forced-colors:-outline-offset-3",
      "forced-colors:outline-[Highlight]",
    ];
    const [picked, other] = screen.getAllByRole("listitem");
    expect(picked).toHaveClass(...frame);
    expectNoClass(other, ...frame);
  });

  it("picks the card when its label is clicked", () => {
    const onChange = renderCards();

    fireEvent.click(screen.getByText("Signal Fire (1998)"));

    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it("tints the picked card and leaves the other muted", () => {
    renderCards();

    const [picked, other] = screen.getAllByRole("listitem");
    expect(picked).toHaveAttribute("data-state", "checked");
    expect(picked).toHaveClass("border-primary", "bg-primary/10");
    expect(other).toHaveAttribute("data-state", "unchecked");
    expect(other).toHaveClass("border-border", "bg-muted/60");
    expectNoClass(other, "border-primary", "bg-primary/10");
  });

  it("keeps the footer out of the radio's name and ties it in as a description", () => {
    renderCards();

    const other = screen.getByRole("radio", { name: "Signal Fire (1998)" });
    expect(other).toHaveAccessibleDescription("Already in your library");
    const footer = screen.getByText("Already in your library");
    expect(footer.closest("label")).toBeNull();
    expect(footer.closest("li")).toBe(other.closest("li"));
  });

  it("is a div unless asked to be a list item", () => {
    render(
      <RadioCard id="solo" name="solo" checked={false} onChange={vi.fn()}>
        Solo
      </RadioCard>,
    );

    expect(screen.getByRole("radio", { name: "Solo" }).parentElement?.tagName).toBe("DIV");
  });
});

describe("busy fields", () => {
  it("keep focus, take no change, and show it", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <>
        <NativeSelect aria-label="Season" busy value="1" onChange={onChange}>
          <option value="1">Season 1</option>
          <option value="2">Season 2</option>
        </NativeSelect>
        <Textarea aria-label="Notes" busy value="Draft" onChange={onChange} />
        <Checkbox aria-label="Admin" busy checked={false} onCheckedChange={onChange} />
        <RadioCard id="a" name="pick" busy checked onChange={onChange} onKeyDown={onChange}>One</RadioCard>
        <RadioCard id="b" name="pick" busy checked={false} onChange={onChange}>Two</RadioCard>
      </>,
    );
    const notes = screen.getByRole("textbox", { name: "Notes" });
    const admin = screen.getByRole("checkbox", { name: "Admin" });
    const season = screen.getByRole("combobox", { name: "Season" });
    const [one, two] = screen.getAllByRole("radio");

    season.focus();
    // Neither the keys nor a press opens its list; Tab still leaves it.
    expect(fireEvent.keyDown(season, { key: "ArrowDown" })).toBe(false);
    expect(fireEvent.mouseDown(season)).toBe(false);
    expect(fireEvent.keyDown(season, { key: "Tab" })).toBe(true);
    fireEvent.change(season, { target: { value: "2" } });
    expect(season).toHaveValue("1");

    await user.type(notes, "!");
    expect(notes).toHaveFocus();
    expect(notes).toHaveAttribute("readonly");
    await user.click(admin);
    expect(admin).toHaveFocus();
    expect(admin).not.toBeChecked();
    await user.click(two);
    one.focus();
    await user.keyboard("{ArrowDown}");
    expect(one).toHaveFocus();
    expect(one).toBeChecked();
    expect(two).not.toBeChecked();

    expect(onChange).not.toHaveBeenCalled();
    for (const control of [season, admin, one, two]) {
      expect(control).toBeEnabled();
      expect(control).toHaveAttribute("aria-disabled", "true");
    }
    const busyClasses = BUSY_CONTROL_CLASS.split(" ");
    for (const shown of [season, notes, admin, one.parentElement]) expect(shown).toHaveClass(...busyClasses);
  });
});
