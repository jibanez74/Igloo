import { createRef, useState } from "react";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Disc3, Grid3X3 } from "lucide-react";
import { afterEach, describe, expect, it, vi } from "vitest";
import LibraryTabs, { type LibraryTab } from "@/components/shared/LibraryTabs";
import { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import {
  CONTENT_FADE_ENTER_CLASS,
  CONTENT_FADE_EXIT_CLASS,
  CONTENT_FADE_TRANSITION_MS,
  LIBRARY_TAB_TRIGGER_CLASS,
  LIBRARY_TABS_LIST_CLASS,
  MOTION_SECTION_ENTER_DELAYED_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

type Tab = "all" | "albums";

function Harness({
  tabs,
  onChange,
}: {
  tabs: readonly LibraryTab<Tab>[];
  onChange: (tab: Tab) => void;
}) {
  const [tab, setTab] = useState<Tab>("all");
  const fade = useContentFadeTransition();

  return (
    <LibraryTabs
      tabs={tabs}
      value={tab}
      onChange={async next => {
        onChange(next);
        setTab(next);
      }}
      fade={fade}
      listClassName="grid-cols-2"
    >
      <p>{tab} panel</p>
    </LibraryTabs>
  );
}

afterEach(() => {
  vi.useRealTimers();
});

describe("LibraryTabs", () => {
  it("renders one labelled trigger per tab, its icon hidden, and the ref on its trigger", () => {
    const albumsRef = createRef<HTMLButtonElement>();
    const { container } = render(
      <Harness
        tabs={[
          { value: "all", label: "All Music", icon: Grid3X3 },
          { value: "albums", label: "Albums", icon: Disc3, ref: albumsRef },
        ]}
        onChange={() => {}}
      />,
    );

    expect(container.firstElementChild).toHaveClass(
      ...MOTION_SECTION_ENTER_DELAYED_CLASS.split(" "),
    );
    expect(screen.getByRole("tablist")).toHaveClass(
      ...cn(LIBRARY_TABS_LIST_CLASS, "grid-cols-2").split(" "),
    );

    const all = screen.getByRole("tab", { name: "All Music" });
    const albums = screen.getByRole("tab", { name: "Albums" });
    expect(all).toHaveAttribute("aria-selected", "true");
    expect(albums).toHaveAttribute("aria-selected", "false");
    expect(albums).toHaveClass(...LIBRARY_TAB_TRIGGER_CLASS.split(" "));
    expect(albumsRef.current).toBe(albums);

    const icon = albums.querySelector("svg");
    expect(icon).toHaveAttribute("aria-hidden", "true");
    expect(icon).toHaveClass("mr-1.5", "size-4", "max-[360px]:hidden", "sm:mr-2");

    const panel = screen.getByRole("tabpanel");
    expect(panel).toHaveClass("mt-5", "sm:mt-6");
    expect(screen.getByText("all panel").parentElement).toHaveClass(
      ...CONTENT_FADE_ENTER_CLASS.split(" "),
    );
  });

  it("fades the open panel out before it shows the chosen tab", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const onChange = vi.fn();
    render(
      <Harness
        tabs={[
          { value: "all", label: "All Music", icon: Grid3X3 },
          { value: "albums", label: "Albums", icon: Disc3 },
        ]}
        onChange={onChange}
      />,
    );

    await user.click(screen.getByRole("tab", { name: "Albums" }));

    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByText("all panel").parentElement).toHaveClass(
      ...CONTENT_FADE_EXIT_CLASS.split(" "),
    );

    await act(async () => {
      vi.advanceTimersByTime(CONTENT_FADE_TRANSITION_MS);
    });

    expect(onChange).toHaveBeenCalledExactlyOnceWith("albums");
    expect(screen.getByText("albums panel").parentElement).toHaveClass(
      ...CONTENT_FADE_ENTER_CLASS.split(" "),
    );
  });
});
