// AI-budget van de organisatie. Is het maandbudget op, dan stoppen alleen de vraagbox bij Trends en de
// automatische weekoverzichten; de hulpknop op de slingbag werkt altijd door.
import { useEffect } from "react";
import { useAuth } from "../auth/AuthContext";
import type { Schemas } from "./client";
import { ApiCallError, useLoad, type LoadState } from "./useApi";

/** GET /v1/ai/budget. Alleen beheerders krijgen de bedragen (spent_eur en spent_usd). */
export type AiBudgetStatus = Schemas["AiBudgetStatus"];

/** Onderdelen die stoppen als het maandbudget op is. De hulpknop staat hier bewust nooit tussen. */
export type AiBudgetFeature = AiBudgetStatus["paused_features"][number];

/** HTTP-status waarmee de API meldt dat het AI-budget van de maand op is (code budget_bereikt). */
export const BUDGET_OP_STATUS = 402;

/** Staat dit onderdeel stil omdat het budget op is? */
export function isPaused(status: AiBudgetStatus | undefined, feature: AiBudgetFeature): boolean {
  return Boolean(status?.paused_features.includes(feature));
}

const BUDGET_CHANGED = "slingbag:ai-budget-gewijzigd";

/** Laat alle budgetweergaven opnieuw laden, bijvoorbeeld nadat een beheerder het budget wijzigde. */
export function notifyBudgetChanged() {
  window.dispatchEvent(new Event(BUDGET_CHANGED));
}

/**
 * Budgetstatus van deze maand. Fouten (bijvoorbeeld geen rechten) laten de status leeg: wie het budget
 * niet mag zien, krijgt dan gewoon geen melding vooraf.
 */
export function useAiBudget(enabled = true): LoadState<AiBudgetStatus | undefined> {
  const { api } = useAuth();
  const state = useLoad<AiBudgetStatus | undefined>(
    () => (enabled ? api.GET("/v1/ai/budget") : Promise.resolve({ data: undefined })),
    [api, enabled],
  );
  const reload = state.reload;
  useEffect(() => {
    if (!enabled) return;
    const listener = () => void reload();
    window.addEventListener(BUDGET_CHANGED, listener);
    return () => window.removeEventListener(BUDGET_CHANGED, listener);
  }, [enabled, reload]);
  return state;
}

/** Waar als de API meldt dat het AI-budget van de maand op is. */
export function isBudgetOp(err: unknown): boolean {
  return err instanceof ApiCallError && err.status === BUDGET_OP_STATUS;
}

export const budgetTexts = {
  vraagbox:
    "Het AI-budget van deze maand is op. Daarom beantwoordt de vraagbox nu geen nieuwe vragen, tot de nieuwe maand begint of een beheerder het budget verhoogt. Eerdere antwoorden blijven zichtbaar en de hulpknop op de slingbag werkt gewoon door.",
  weekoverzicht:
    "Het AI-budget van deze maand is op. Daarom wordt er nu geen nieuw weekoverzicht gemaakt, tot de nieuwe maand begint of een beheerder het budget verhoogt. De hulpknop op de slingbag werkt gewoon door.",
};
