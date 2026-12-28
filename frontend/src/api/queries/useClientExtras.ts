import { useQuery, useQueryClient } from '@tanstack/react-query';

import { HttpUtil } from '@/utils';
import type { Msg } from '@/utils';

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' }, silent: true } as const;
const SILENT = { silent: true } as const;
const BASE = '/panel/api/clients';

// Plan template (backend model.Plan): totalGB is bytes, 0 = unlimited;
// durationDays 0 = no expiry; price is in the operator's currency unit.
export interface ClientPlan {
  id: number;
  name: string;
  totalGB: number;
  durationDays: number;
  price: number;
  createdAt?: number;
  updatedAt?: number;
}

export interface PlanInput {
  name: string;
  totalGB: number;
  durationDays: number;
  price: number;
}

export type PlanApplyMode = 'extend' | 'fromNow';

export interface ApplyPlanResult {
  email: string;
  plan: ClientPlan | null;
  mode: string;
  totalGB: number;
  expiryTime: number;
}

export interface BulkSkip {
  email: string;
  reason: string;
}

export interface BulkCreatedFromName {
  email: string;
  subId: string;
  subLinks: string[] | null;
  totalGB: number;
  expiryTime: number;
}

export interface BulkCreateFromNamesResult {
  created: BulkCreatedFromName[] | null;
  skipped: BulkSkip[] | null;
}

export interface BulkCreateFromNamesInput {
  names: string[];
  planId?: number;
  totalGB?: number;
  durationDays?: number;
  inboundIds: number[];
  group?: string;
  testHours?: number;
}

export type BulkRenewScope = 'all' | 'group' | 'emails';

export interface BulkRenewInput {
  scope: BulkRenewScope;
  group?: string;
  emails?: string[];
  addDays: number;
  addBytes?: number;
}

export interface BulkRenewResult {
  adjusted: number;
  skipped?: BulkSkip[] | null;
}

export interface CustomerMessage {
  email: string;
  subId: string;
  subLinks: string[] | null;
  totalGB: number;
  usedTraffic: number;
  remainingTraffic: number;
  expiryTime: number;
  expiryJalali: string;
  autoDeleteAt: number;
  support: string;
  text: string;
}

export interface RotateUuidResult {
  email: string;
  uuid: string;
  rotated: string[] | null;
}

export interface TestClientRow {
  id?: number;
  clientId?: number;
  email: string;
  autoDeleteAt: number;
}

export const clientExtrasKeys = {
  plans: ['clients', 'plans'] as const,
  testClients: ['clients', 'testClients'] as const,
};

// Mutations below are plain calls; callers refresh the client list through
// the page's existing refresh() so invalidation stays in one place.
export function useClientPlans(enabled = true) {
  return useQuery({
    queryKey: clientExtrasKeys.plans,
    enabled,
    staleTime: 30_000,
    queryFn: async (): Promise<ClientPlan[]> => {
      const msg = await HttpUtil.get<ClientPlan[]>(`${BASE}/plans`, undefined, SILENT);
      if (!msg?.success) throw new Error(msg?.msg || 'Failed to load plans');
      return Array.isArray(msg.obj) ? msg.obj : [];
    },
  });
}

export function useInvalidateClientPlans() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: clientExtrasKeys.plans });
}

export function createPlan(input: PlanInput): Promise<Msg<ClientPlan>> {
  return HttpUtil.post(`${BASE}/plans/create`, input, JSON_HEADERS);
}

export function updatePlan(id: number, input: PlanInput): Promise<Msg<ClientPlan>> {
  return HttpUtil.post(`${BASE}/plans/update/${id}`, input, JSON_HEADERS);
}

export function deletePlan(id: number): Promise<Msg<{ id: number }>> {
  return HttpUtil.post(`${BASE}/plans/delete/${id}`, undefined, SILENT);
}

export function applyPlan(
  email: string,
  planId: number,
  mode: PlanApplyMode,
  resetTraffic: boolean,
): Promise<Msg<ApplyPlanResult>> {
  return HttpUtil.post(
    `${BASE}/plans/apply/${encodeURIComponent(email)}`,
    { planId, mode, resetTraffic },
    JSON_HEADERS,
  );
}

export function bulkCreateFromNames(
  input: BulkCreateFromNamesInput,
): Promise<Msg<BulkCreateFromNamesResult>> {
  return HttpUtil.post(`${BASE}/bulkCreateFromNames`, input, JSON_HEADERS);
}

export function bulkRenewClients(input: BulkRenewInput): Promise<Msg<BulkRenewResult>> {
  return HttpUtil.post(`${BASE}/bulkRenew`, input, JSON_HEADERS);
}

export function fetchCustomerMessage(email: string): Promise<Msg<CustomerMessage>> {
  return HttpUtil.get(`${BASE}/${encodeURIComponent(email)}/customerMessage`, undefined, SILENT);
}

export function rotateClientUuid(email: string): Promise<Msg<RotateUuidResult>> {
  return HttpUtil.post(`${BASE}/${encodeURIComponent(email)}/rotateUuid`, undefined, SILENT);
}

export function markTestClient(
  email: string,
  testHours: number,
): Promise<Msg<{ email: string; autoDeleteAt: number }>> {
  return HttpUtil.post(
    `${BASE}/${encodeURIComponent(email)}/testClient`,
    { testHours },
    JSON_HEADERS,
  );
}

export function unmarkTestClient(email: string): Promise<Msg<{ email: string }>> {
  return HttpUtil.delete(`${BASE}/${encodeURIComponent(email)}/testClient`, SILENT);
}

// The paged list does not carry autoDeleteAt, so the test badge reads this
// small marker list and merges it by email.
export function useTestClients() {
  return useQuery({
    queryKey: clientExtrasKeys.testClients,
    staleTime: 30_000,
    queryFn: async (): Promise<TestClientRow[]> => {
      const msg = await HttpUtil.get<TestClientRow[]>(`${BASE}/testClients`, undefined, SILENT);
      if (!msg?.success) throw new Error(msg?.msg || 'Failed to load test clients');
      return Array.isArray(msg.obj) ? msg.obj : [];
    },
  });
}

export function useInvalidateTestClients() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: clientExtrasKeys.testClients });
}
