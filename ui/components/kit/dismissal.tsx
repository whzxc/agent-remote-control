import {
  useLayoutEffect,
  useRef,
  useState,
  type ReactElement
} from "react";
import { useI18n } from "../../i18n/react";
import { Button } from "./button";
import { cn } from "./utils";

export type DismissalStatus = "none" | "discard" | "running";

/** A submitted draft becomes the baseline; edits after that attempt are dirty again. */
export function useSubmittedDirty<T>(
  draft: T,
  edited: boolean,
): { dirty: boolean; submit: (value?: T) => void } {
  const snapshot = JSON.stringify(draft);
  const [submitted, setSubmitted] = useState<string>();
  return {
    dirty: submitted === undefined ? edited : snapshot !== submitted,
    submit: (value: T = draft) => setSubmitted(JSON.stringify(value)),
  };
}

export function DismissalFooter({
  status,
  cancellable = false,
  onDiscard,
  onStopAndClose,
  onKeepOpen,
  className,
}: {
  status: DismissalStatus;
  cancellable?: boolean;
  onDiscard: () => void;
  onStopAndClose?: () => void | Promise<void>;
  onKeepOpen: () => void;
  className?: string;
}): ReactElement | null {
  const { t } = useI18n();
  const safeAction = useRef<HTMLButtonElement>(null);

  useLayoutEffect(() => {
    if (status !== "none") {
      safeAction.current?.focus({ preventScroll: true });
    }
  }, [status]);

  if (status === "none") return null;

  return (
    <footer
      data-slot="dismissal-footer"
      role="status"
      className={cn(
        "flex shrink-0 flex-col gap-2.5 border-t border-warning/35 bg-warning/10 px-4 py-3",
        className,
      )}
    >
      <p className="text-small leading-5 text-text-secondary">
        {t(status === "discard" ? "layers.discard" : "layers.runningClose")}
      </p>
      <div className="flex flex-wrap items-center justify-end gap-2">
        {status === "discard" && (
          <Button variant="danger" onClick={onDiscard}>
            {t("layers.discardAction")}
          </Button>
        )}
        {status === "running" && cancellable && onStopAndClose && (
          <Button variant="danger" onClick={() => void onStopAndClose()}>
            {t("layers.stopClose")}
          </Button>
        )}
        <Button
          ref={safeAction}
          variant="primary"
          className="focus-visible:ring-2 focus-visible:ring-accent"
          onClick={onKeepOpen}
        >
          {t(status === "discard" ? "layers.keepEditing" : "layers.keepOpen")}
        </Button>
      </div>
    </footer>
  );
}
