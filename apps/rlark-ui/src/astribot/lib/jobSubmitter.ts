// Who submitted a Job; one without a submitter was made by the person who created it, unless a service account did.
export function jobSubmitter(annotations: Record<string, string> | undefined): string | undefined {
  const creator = annotations?.["rlark.io/created-by"]?.trim();
  const person = creator?.startsWith("service-account:") ? undefined : creator;
  return annotations?.["rlark.io/submitted-by"]?.trim() || person || undefined;
}
