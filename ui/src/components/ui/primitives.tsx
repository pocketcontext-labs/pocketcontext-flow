import type * as React from "react";
import { Button as UIButton } from "@ui-sdk/react/button";
import {
  Dialog,
  DialogBackdrop,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@ui-sdk/react/dialog";
import { Switch as UISwitch, SwitchThumb } from "@ui-sdk/react/switch";
import { Tabs, TabsList, TabsPanel, TabsTab } from "@ui-sdk/react/tabs";
import {
  Toast,
  ToastDescription,
  ToastRegion,
  ToastTitle,
  toast,
} from "@ui-sdk/react/toast";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
export type ButtonSize = "md" | "sm" | "icon";

export function Button({
  variant = "secondary",
  size = "md",
  className = "",
  type = "button",
  onClick,
  disabled,
  children,
  ...rest
}: {
  variant?: ButtonVariant;
  size?: ButtonSize;
  className?: string;
  type?: "button" | "submit" | "reset";
  onClick?: (event: React.MouseEvent<HTMLElement>) => unknown;
  disabled?: boolean;
  title?: string;
  "aria-label"?: string;
  children?: React.ReactNode;
}) {
  const cls = [
    "pc-btn",
    `pc-btn--${variant}`,
    size !== "md" ? `pc-btn--${size}` : "",
    className,
  ]
    .filter(Boolean)
    .join(" ");
  return (
    <UIButton
      type={type}
      disabled={disabled}
      onClick={onClick}
      className={cls}
      {...rest}
    >
      {children}
    </UIButton>
  );
}

export function Switch({
  checked,
  onCheckedChange,
  disabled,
  "aria-label": ariaLabel,
}: {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
  "aria-label"?: string;
}) {
  return (
    <UISwitch
      checked={checked}
      disabled={disabled}
      aria-label={ariaLabel}
      onCheckedChange={(v) => onCheckedChange(Boolean(v))}
      className="pc-switch"
    >
      <SwitchThumb className="pc-switch-thumb" />
    </UISwitch>
  );
}

export function AppToastRegion() {
  return (
    <ToastRegion className="pc-toast-region">
      {(item) => (
        <Toast key={item.id} className="pc-toast">
          {item.title && <ToastTitle className="font-semibold">{item.title}</ToastTitle>}
          {item.description && (
            <ToastDescription className="text-xs opacity-80 mt-0.5">
              {item.description}
            </ToastDescription>
          )}
        </Toast>
      )}
    </ToastRegion>
  );
}

export {
  Dialog,
  DialogBackdrop,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
  Tabs,
  TabsList,
  TabsPanel,
  TabsTab,
  toast,
};
