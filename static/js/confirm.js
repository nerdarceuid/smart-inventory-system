(function () {
	"use strict";

	let pendingConfirm = null;
	let previousFocus = null;

	function getModalElements() {
		const backdrop = document.getElementById("global-confirm-modal");
		if (!backdrop) return null;
		return {
			backdrop,
			dialog: document.getElementById("global-confirm-dialog"),
			badge: document.getElementById("global-confirm-badge"),
			title: document.getElementById("global-confirm-title"),
			message: document.getElementById("global-confirm-message"),
			cancelBtn: document.getElementById("global-confirm-cancel"),
			acceptBtn: document.getElementById("global-confirm-accept"),
			closeBtn: document.getElementById("global-confirm-close"),
		};
	}

	function applyTone(els, tone) {
		const normalized = tone === "danger" || tone === "warning" ? tone : "primary";

		els.dialog.classList.remove("border-slate-300", "border-orange-300", "border-rose-300", "border-amber-300");
		els.badge.classList.remove(
			"bg-orange-50", "text-orange-700", "border-orange-200",
			"bg-rose-50", "text-rose-700", "border-rose-200",
			"bg-amber-50", "text-amber-800", "border-amber-200"
		);
		els.acceptBtn.classList.remove(
			"bg-orange-500", "hover:bg-orange-600",
			"bg-rose-600", "hover:bg-rose-700",
			"bg-amber-600", "hover:bg-amber-700"
		);

		if (normalized === "danger") {
			els.dialog.classList.add("border-rose-300");
			els.badge.classList.add("bg-rose-50", "text-rose-700", "border-rose-200");
			els.badge.textContent = "Confirm Sensitive Action";
			els.acceptBtn.classList.add("bg-rose-600", "hover:bg-rose-700");
		} else if (normalized === "warning") {
			els.dialog.classList.add("border-amber-300");
			els.badge.classList.add("bg-amber-50", "text-amber-800", "border-amber-200");
			els.badge.textContent = "Confirm Stock Change";
			els.acceptBtn.classList.add("bg-orange-500", "hover:bg-orange-600");
		} else {
			els.dialog.classList.add("border-orange-300");
			els.badge.classList.add("bg-orange-50", "text-orange-700", "border-orange-200");
			els.badge.textContent = "Confirmation Required";
			els.acceptBtn.classList.add("bg-orange-500", "hover:bg-orange-600");
		}
	}

	function closeModal() {
		const els = getModalElements();
		if (!els) return;
		els.backdrop.classList.add("hidden");
		els.backdrop.setAttribute("aria-hidden", "true");
		pendingConfirm = null;
		if (previousFocus && typeof previousFocus.focus === "function") {
			previousFocus.focus();
		}
		previousFocus = null;
	}

	function openModal(options) {
		const els = getModalElements();
		if (!els) {
			if (options && typeof options.onConfirm === "function") {
				options.onConfirm();
			}
			return;
		}

		previousFocus = document.activeElement;
		els.title.textContent = (options && options.title) || "Confirm Action";
		els.message.textContent = (options && options.message) || "Are you sure you want to proceed?";
		els.acceptBtn.textContent = (options && options.confirmLabel) || "Confirm";
		applyTone(els, options && options.tone);

		pendingConfirm = options && typeof options.onConfirm === "function" ? options.onConfirm : null;

		els.backdrop.classList.remove("hidden");
		els.backdrop.setAttribute("aria-hidden", "false");
		els.acceptBtn.focus();
	}

	window.smartConfirm = openModal;

	function buildDynamicMessage(elt, fallback) {
		if (!elt || !elt.dataset) return fallback;

		if (elt.dataset.confirmUserEmail && elt.elements) {
			const role = elt.elements.role ? elt.elements.role.value : "";
			const activeVal = elt.elements.is_active ? elt.elements.is_active.value : "";
			const statusLabel = activeVal === "false" ? "Disabled" : "Active";
			if (role) {
				return (
					"Update " +
					elt.dataset.confirmUserEmail +
					" to " +
					role +
					" (" +
					statusLabel +
					")? Active sessions for this user will be signed out immediately."
				);
			}
		}

		return fallback;
	}

	document.addEventListener("click", function (e) {
		const els = getModalElements();
		if (!els || els.backdrop.classList.contains("hidden")) return;

		if (e.target === els.backdrop || e.target === els.cancelBtn || e.target === els.closeBtn) {
			closeModal();
			return;
		}

		if (e.target === els.acceptBtn) {
			const cb = pendingConfirm;
			closeModal();
			if (cb) cb();
		}
	});

	window.addEventListener(
		"keydown",
		function (e) {
			if (e.key !== "Escape") return;
			const els = getModalElements();
			if (!els || els.backdrop.classList.contains("hidden")) return;
			e.preventDefault();
			e.stopImmediatePropagation();
			closeModal();
		},
		true
	);

	// Intercept HTMX requests carrying hx-confirm so every HTMX confirmation uses the app's modal.
	document.addEventListener("htmx:confirm", function (e) {
		if (!e.detail || !e.detail.question) return;
		e.preventDefault();

		const elt = e.detail.elt;
		const ds = (elt && elt.dataset) || {};
		openModal({
			title: ds.confirmTitle || "Confirm Action",
			message: buildDynamicMessage(elt, e.detail.question),
			confirmLabel: ds.confirmLabel || "Confirm",
			tone: ds.confirmTone || "primary",
			onConfirm: function () {
				e.detail.issueRequest(true);
			},
		});
	});

	// Intercept non-HTMX forms marked with data-confirm-submit="true" (such as Sign Out).
	document.addEventListener("submit", function (e) {
		const form = e.target;
		if (!form || !form.dataset || form.dataset.confirmSubmit !== "true") return;

		if (form.dataset.confirmed === "true") {
			delete form.dataset.confirmed;
			return;
		}

		e.preventDefault();
		openModal({
			title: form.dataset.confirmTitle || "Confirm Action",
			message: form.dataset.confirmMessage || "Are you sure you want to proceed?",
			confirmLabel: form.dataset.confirmLabel || "Confirm",
			tone: form.dataset.confirmTone || "primary",
			onConfirm: function () {
				form.dataset.confirmed = "true";
				form.submit();
			},
		});
	});
})();
