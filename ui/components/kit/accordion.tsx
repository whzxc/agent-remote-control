import { Accordion as AccordionPrimitive } from "@base-ui/react/accordion";
import type * as React from "react";
import { stateClass } from "./utils";

export const Accordion: typeof AccordionPrimitive.Root = AccordionPrimitive.Root;

export function AccordionPanel({
  className,
  ...props
}: AccordionPrimitive.Panel.Props): React.ReactElement {
  return (
    <AccordionPrimitive.Panel
      data-slot="accordion-panel"
      className={stateClass(
        "h-[var(--accordion-panel-height,auto)] overflow-hidden transition-[height,opacity] duration-(--motion-base) ease-(--ease-enter) data-starting-style:h-0 data-starting-style:opacity-0 data-ending-style:h-0 data-ending-style:opacity-0 motion-reduce:transition-none",
        className,
      )}
      {...props}
    />
  );
}

export { AccordionPrimitive, AccordionPanel as AccordionContent };
