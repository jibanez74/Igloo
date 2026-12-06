import type { ReactNode, Ref } from "react";
import type { LucideIcon } from "lucide-react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import type { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import {
  CONTENT_FADE_ENTER_CLASS,
  CONTENT_FADE_EXIT_CLASS,
  LIBRARY_TAB_TRIGGER_CLASS,
  LIBRARY_TABS_LIST_CLASS,
  MOTION_SECTION_ENTER_DELAYED_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

export type LibraryTab<T extends string> = {
  value: T;
  label: string;
  icon: LucideIcon;
  /** For a panel that hands focus back to its own tab. */
  ref?: Ref<HTMLButtonElement>;
};

type LibraryTabsProps<T extends string> = {
  tabs: readonly LibraryTab<T>[];
  value: T;
  /** Shows the tab, once the open panel has faded out. */
  onChange: (tab: T) => Promise<void>;
  /** The page's fade, so a switch from outside the tabs (a menu) fades too. */
  fade: ReturnType<typeof useContentFadeTransition>;
  /** The list's columns at each width. */
  listClassName: string;
  children: ReactNode;
};

/** A library page's URL-driven tabs, the open panel fading between them. */
export default function LibraryTabs<T extends string>({
  tabs,
  value,
  onChange,
  fade,
  listClassName,
  children,
}: LibraryTabsProps<T>) {
  return (
    <Tabs
      value={value}
      onValueChange={next =>
        fade.runTransition({
          shouldAnimate: next !== value,
          onTransition: () => onChange(next as T),
        })
      }
      className={MOTION_SECTION_ENTER_DELAYED_CLASS}
    >
      <TabsList className={cn(LIBRARY_TABS_LIST_CLASS, listClassName)}>
        {tabs.map(({ value: tab, label, icon: Icon, ref }) => (
          <TabsTrigger
            key={tab}
            value={tab}
            ref={ref}
            className={LIBRARY_TAB_TRIGGER_CLASS}
          >
            <Icon
              className="mr-1.5 size-4 shrink-0 max-[360px]:hidden sm:mr-2"
              aria-hidden="true"
            />
            {label}
          </TabsTrigger>
        ))}
      </TabsList>

      <TabsContent value={value} className="mt-5 sm:mt-6">
        <div
          key={value}
          className={
            fade.isExiting ? CONTENT_FADE_EXIT_CLASS : CONTENT_FADE_ENTER_CLASS
          }
        >
          {children}
        </div>
      </TabsContent>
    </Tabs>
  );
}
