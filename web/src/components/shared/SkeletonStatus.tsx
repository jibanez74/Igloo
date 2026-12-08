import type { ReactNode } from "react";

type SkeletonStatusProps = {
  label: string;
  className?: string;
  children: ReactNode;
};

/** One `role="status"`, so the wait is announced once (§3.4). */
export default function SkeletonStatus({
  label,
  className,
  children,
}: SkeletonStatusProps) {
  return (
    <div className={className} role="status" aria-label={label}>
      <span className="sr-only">{label}...</span>
      <div aria-hidden="true">{children}</div>
    </div>
  );
}
