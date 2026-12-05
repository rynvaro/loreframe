import { PropertyForms, type PropertyFormsProps } from "../PropertyForms";
import { selectionLabel } from "../resource-selection";

type InspectorProps = Omit<PropertyFormsProps, "selection"> & {
  selection: PropertyFormsProps["selection"] | null;
  blocked: boolean;
  formKey: string;
};

export function ResourceInspector({ selection, blocked, formKey, ...form }: InspectorProps) {
  return (
    <div className="ed-panel">
      <h2>Edit</h2>
      {selection ? (
        <fieldset
          disabled={blocked}
          className="ed-freeze"
        >
           <h3>{selectionLabel(selection)}</h3>
          <PropertyForms
            key={formKey}
            selection={selection}
            {...form}
          />
        </fieldset>
      ) : (
        <p className="ed-status">
          Select a resource to edit it. Unsaved edits are kept in the
          buffer until you save or discard them.
        </p>
      )}
    </div>
  );
}
