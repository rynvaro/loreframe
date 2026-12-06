import { useStudioText } from "../studio-copy";
import { PropertyForms, type PropertyFormsProps } from "../PropertyForms";
import { contextualSelectionLabel } from "../resource-selection";

type InspectorProps = Omit<PropertyFormsProps, "selection"> & {
  selection: PropertyFormsProps["selection"] | null;
  blocked: boolean;
  formKey: string;
};

export function ResourceInspector({ selection, blocked, formKey, ...form }: InspectorProps) {
  const t = useStudioText();
  return (
    <div className="ed-panel">
      <h2>{t("Edit")}</h2>
      {selection ? (
        <fieldset
          disabled={blocked}
          className="ed-freeze"
        >
           <h3>{contextualSelectionLabel(selection, form.definition, t)}</h3>
          <PropertyForms
            key={formKey}
            selection={selection}
            {...form}
          />
        </fieldset>
      ) : (
        <p className="ed-status">
          {t("Select a resource to edit it. Unsaved edits are kept in the buffer until you save or discard them.")}</p>
      )}
    </div>
  );
}
