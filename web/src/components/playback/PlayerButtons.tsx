import type { ComponentProps } from "react";
import {
  PLAYER_ICON_BUTTON_CLASS,
  PLAYER_PRIMARY_BUTTON_CLASS,
} from "@/lib/constants";
import { cn } from "@/lib/utils";

// Plain buttons on the PLAYER_* recipes, not Button variants: the player's
// controls are tuned together (§3.5).

export function PlayerIconButton({
  className,
  type = "button",
  ...props
}: ComponentProps<"button">) {
  return (
    <button
      type={type}
      className={cn(PLAYER_ICON_BUTTON_CLASS, "size-10 hover:bg-accent", className)}
      {...props}
    />
  );
}

export function PlayerPlayButton({
  className,
  type = "button",
  ...props
}: ComponentProps<"button">) {
  return (
    <button
      type={type}
      className={cn(PLAYER_PRIMARY_BUTTON_CLASS, "size-14 shadow-glow", className)}
      {...props}
    />
  );
}
