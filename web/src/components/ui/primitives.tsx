// Fields are 16px on phones: iOS zooms the page into a smaller one.
import * as React from "react";
import { cn } from "@/lib/utils";

export const Input = React.forwardRef<HTMLInputElement, React.InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => (
    <input
      ref={ref}
      className={cn(
        "flex h-11 w-full min-w-0 rounded-md border border-input bg-card px-3 py-2 text-base placeholder:text-muted-foreground disabled:opacity-50 md:h-10 md:text-sm",
        className
      )}
      {...props}
    />
  )
);
Input.displayName = "Input";

export const Textarea = React.forwardRef<HTMLTextAreaElement, React.TextareaHTMLAttributes<HTMLTextAreaElement>>(
  ({ className, ...props }, ref) => (
    <textarea
      ref={ref}
      className={cn(
        "flex min-h-[44px] w-full resize-none bg-transparent px-3 py-2.5 text-base placeholder:text-muted-foreground disabled:opacity-50 md:text-[15px]",
        className
      )}
      {...props}
    />
  )
);
Textarea.displayName = "Textarea";

export function Badge({
  className,
  variant = "default",
  ...props
}: React.HTMLAttributes<HTMLSpanElement> & { variant?: "default" | "muted" | "danger" | "warn" }) {
  const styles = {
    default: "border-primary/40 text-primary",
    muted: "border-border text-muted-foreground",
    danger: "border-destructive/50 text-destructive",
    warn: "border-warning/50 text-warning",
  }[variant];
  return (
    <span
      className={cn("inline-flex items-center shrink-0 rounded border px-1.5 py-0.5 text-xs font-medium", styles, className)}
      {...props}
    />
  );
}
