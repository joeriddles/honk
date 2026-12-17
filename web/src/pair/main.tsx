import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import PairApp from "./PairApp.tsx";
import "../style.css";
import "./pair.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <PairApp />
  </StrictMode>,
);
