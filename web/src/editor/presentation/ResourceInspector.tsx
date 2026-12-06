import { useStudioText } from "../studio-copy";
import { PropertyForms, type PropertyFormsProps } from "../PropertyForms";
import { contextualSelectionLabel } from "../resource-selection";

type InspectorProps = Omit<PropertyFormsProps, "selection"> & {
  selection: PropertyFormsProps["selection"] | null;
  blocked: boolean;
  formKey: string;
  onEditAction?: (actionId: string) => void;
};

export function ResourceInspector({ selection, blocked, formKey, onEditAction, ...form }: InspectorProps) {
  const t = useStudioText();
  const element = selection?.kind === "element"
    ? form.definition.pages[selection.pageId]?.elements.find(item => item.id === selection.id)
    : undefined;
  const actionId = element?.actionId;
  const action = actionId ? form.definition.actions[actionId] : undefined;
  const feedback = action?.effects.filter(effect => effect.kind === "notify").map(effect => effect.text).filter(Boolean);
  return (
    <div className="ed-panel">
      <h2>{t("Edit")}</h2>
      {selection ? (
        <fieldset
          disabled={blocked}
          className="ed-freeze"
        >
           <h3>{contextualSelectionLabel(selection, form.definition, t)}</h3>
          {action && actionId && <section className="studio-action-feedback" aria-label={t("Existing action feedback")}>
            <strong>{t("Existing action feedback")}</strong>
            {feedback?.length ? <ul>{feedback.map((value, index) => <li key={index}>{value}</li>)}</ul>
              : <p className="ed-status">{t("This action has no notification text.")}</p>}
            {onEditAction && <button className="ed-button" type="button" onClick={() => onEditAction(actionId)}>
              {t("Edit action")}
            </button>}
          </section>}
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
