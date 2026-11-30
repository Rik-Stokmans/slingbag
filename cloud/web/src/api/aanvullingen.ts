// Aanvullingen op het API-contract die nog niet in openapi.yaml (en dus schema.d.ts) staan.
//
// De API-kant voegt deze routes en velden toe aan cloud/api/openapi.yaml: budgetstatus, transcripten
// delen per cliënt, transcripten lijsten en lezen, en de bewaartermijn voor transcripten. Tot dat
// contract er is, beschrijft dit bestand de vorm die de web-app verwacht, in dezelfde opbouw als de
// gegenereerde typen. Zodra openapi.yaml ze bevat: `npm run gen:api`, de aanroepen via `aanvulling(api)`
// vervangen door `api` en dit bestand weghalen. Verschillen in namen wijst de compiler dan aan.
import type { Client } from "openapi-fetch";
import type { ApiClient } from "./client";
import type { components } from "./schema";

type S = components["schemas"];
type ErrorResponse = { headers: { [name: string]: unknown }; content: { "application/json": S["Error"] } };
type Json<T> = { headers: { [name: string]: unknown }; content: { "application/json": T } };
type OrgHeader = { "X-Org-Id"?: string };

/** Onderdelen die stoppen als het maandbudget op is. De hulpknop staat hier bewust nooit tussen. */
export type AiBudgetFeature = "vraagbox" | "weekoverzicht";

/** GET /v1/ai/budget: hoe staat het AI-budget van deze kalendermaand ervoor? */
export interface AiBudgetStatus {
  /** Kalendermaand, bijvoorbeeld 2026-11. */
  month: string;
  /** Ingesteld maandbudget; null = geen grens. */
  monthly_budget_eur: number | null;
  /** Uitgegeven in deze maand, omgerekend naar euro. */
  spent_eur: number;
  /** Budget bereikt of overschreden. */
  exceeded: boolean;
  /** Wat er nu stilstaat omdat het budget op is (leeg als het budget niet is overschreden). */
  blocked: AiBudgetFeature[];
}

/** Extra velden van de AI-instellingen. */
export interface AiSettingsAanvulling {
  /** Na zoveel dagen verwijdert de cloud gedeelde transcripten automatisch. */
  transcript_bewaartermijn_dagen?: number;
}

/** Bewaartermijn die de app toont zolang de API nog geen waarde geeft. */
export const DEFAULT_TRANSCRIPT_DAYS = 30;

export type AiSettingsMetAanvulling = S["AiSettings"] & AiSettingsAanvulling;
export type AiSettingsInputMetAanvulling = S["AiSettingsInput"] & AiSettingsAanvulling;

/** Extra velden van een cliënt. */
export interface ClientAanvulling {
  /** Transcripten van hulpknopgesprekken naar de cloud sturen. Standaard uit; alleen een beheerder zet dit aan. */
  transcripten_delen?: boolean;
}

export type ClientMetAanvulling = S["Client"] & ClientAanvulling;

/** Eén gedeeld transcript zonder de tekst (lijst). Het lezen van de tekst wordt in het auditlog vastgelegd. */
export interface TranscriptSummary {
  id: string;
  client_id: string;
  device_id: string;
  started_at: string;
  ended_at?: string | null;
  /** Aantal beurten. */
  turns: number;
  /** Wanneer de cloud dit transcript automatisch verwijdert. */
  expires_at: string;
}

export interface TranscriptLine {
  speaker: "client" | "slingbag";
  text: string;
  at?: string;
}

export interface Transcript extends TranscriptSummary {
  lines: TranscriptLine[];
}

interface Base {
  put?: never;
  post?: never;
  delete?: never;
  options?: never;
  head?: never;
  patch?: never;
  trace?: never;
}

export interface AanvullendePaths {
  "/v1/ai/budget": Base & {
    parameters: { query?: never; header?: OrgHeader; path?: never; cookie?: never };
    get: {
      parameters: { query?: never; header?: OrgHeader; path?: never; cookie?: never };
      requestBody?: never;
      responses: { 200: Json<AiBudgetStatus>; 403: ErrorResponse };
    };
  };
  "/v1/ai/settings": Omit<Base, "put"> & {
    parameters: { query?: never; header?: OrgHeader; path?: never; cookie?: never };
    get: {
      parameters: { query?: never; header?: OrgHeader; path?: never; cookie?: never };
      requestBody?: never;
      responses: { 200: Json<AiSettingsMetAanvulling> };
    };
    put: {
      parameters: { query?: never; header?: OrgHeader; path?: never; cookie?: never };
      requestBody: { content: { "application/json": AiSettingsInputMetAanvulling } };
      responses: { 200: Json<AiSettingsMetAanvulling>; 403: ErrorResponse; 422: ErrorResponse };
    };
  };
  "/v1/clients/{clientId}": Omit<Base, "patch"> & {
    parameters: { query?: never; header?: OrgHeader; path: { clientId: string }; cookie?: never };
    get: {
      parameters: { query?: never; header?: OrgHeader; path: { clientId: string }; cookie?: never };
      requestBody?: never;
      responses: { 200: Json<ClientMetAanvulling>; 404: ErrorResponse };
    };
    patch: {
      parameters: { query?: never; header?: OrgHeader; path: { clientId: string }; cookie?: never };
      requestBody: { content: { "application/json": S["ClientUpdate"] & ClientAanvulling } };
      responses: { 200: Json<ClientMetAanvulling>; 403: ErrorResponse; 404: ErrorResponse; 422: ErrorResponse };
    };
  };
  "/v1/clients/{clientId}/transcripts": Base & {
    parameters: { query?: never; header?: OrgHeader; path: { clientId: string }; cookie?: never };
    get: {
      parameters: {
        query?: { limit?: number; cursor?: string };
        header?: OrgHeader;
        path: { clientId: string };
        cookie?: never;
      };
      requestBody?: never;
      responses: {
        200: Json<{ items: TranscriptSummary[]; next_cursor?: string | null }>;
        403: ErrorResponse;
        404: ErrorResponse;
      };
    };
  };
  "/v1/clients/{clientId}/transcripts/{transcriptId}": Base & {
    parameters: { query?: never; header?: OrgHeader; path: { clientId: string; transcriptId: string }; cookie?: never };
    get: {
      parameters: { query?: never; header?: OrgHeader; path: { clientId: string; transcriptId: string }; cookie?: never };
      requestBody?: never;
      responses: { 200: Json<Transcript>; 403: ErrorResponse; 404: ErrorResponse };
    };
  };
}

export type AanvullendeClient = Client<AanvullendePaths>;

/**
 * Dezelfde client (met token en organisatie in de headers), getypt op de aanvullingen. Alleen het type
 * verandert; de verzoeken gaan door dezelfde middleware.
 */
export function aanvulling(api: ApiClient): AanvullendeClient {
  return api as unknown as AanvullendeClient;
}

/** HTTP-status waarmee de API meldt dat het AI-budget van de maand op is. */
export const BUDGET_OP_STATUS = 402;
