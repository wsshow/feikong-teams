export function BrandLogo({ className }: { className: string }) {
  const icon = document.getElementById("app-logo") as HTMLLinkElement | null;
  return <img className={className} src={icon?.href} alt="" />;
}
