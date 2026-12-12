// Horas en la zona del navegador, confirmación de reenvíos y el chat al final.
const format = new Intl.DateTimeFormat("es-MX", { dateStyle: "short", timeStyle: "medium" });

function localize(root) {
  for (const t of root.querySelectorAll("time")) t.textContent = format.format(new Date(t.dateTime));
}

localize(document);
document.addEventListener("htmx:load", (e) => localize(e.detail.elt));

document.addEventListener("submit", (e) => {
  const question = e.target.dataset.confirm;
  if (question && !confirm(question)) e.preventDefault();
});

if (document.querySelector(".chat") && !location.search) scrollTo(0, document.body.scrollHeight);

document.addEventListener("click", async (e) => {
  const id = e.target.dataset?.copy;
  if (!id) return;
  await navigator.clipboard.writeText(document.getElementById(id).textContent);
  e.target.textContent = "Copiada";
});
