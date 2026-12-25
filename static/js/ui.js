(function () {
	"use strict";

	function isEditableTarget(target) {
		if (!target || !target.tagName) return false;
		const tag = target.tagName.toLowerCase();
		return tag === "input" || tag === "textarea" || tag === "select" || target.isContentEditable;
	}

	document.addEventListener("alpine:init", function () {
		const Alpine = window.Alpine;
		if (!Alpine) return;

		Alpine.data("layoutShell", function () {
			return {
				mobileNavOpen: false,
				sseLive: false,
				toggleMobileNav: function () {
					this.mobileNavOpen = !this.mobileNavOpen;
				},
				closeMobileNav: function () {
					this.mobileNavOpen = false;
				},
				markSseOpen: function () {
					this.sseLive = true;
				},
				markSseError: function () {
					this.sseLive = false;
				},
				sseBadgeClass: function () {
					return this.sseLive
						? "border-emerald-300 bg-emerald-50 text-emerald-700"
						: "border-slate-200 bg-slate-50 text-slate-400";
				},
				sseBadgeText: function () {
					return this.sseLive ? "LIVE" : "SYNC";
				},
			};
		});

		Alpine.data("toastItem", function () {
			return {
				show: true,
				init: function () {
					const self = this;
					window.setTimeout(function () {
						self.show = false;
					}, 4500);
				},
				dismiss: function () {
					this.show = false;
				},
			};
		});

		Alpine.data("usersPage", function () {
			return {
				createOpen: false,
				resetOpen: false,
				resetUserId: 0,
				resetEmail: "",
				openCreate: function () {
					this.createOpen = true;
				},
				closeCreate: function () {
					this.createOpen = false;
				},
				openResetFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.resetUserId = ds.userId || 0;
					this.resetEmail = ds.userEmail || "";
					this.resetOpen = true;
				},
				closeReset: function () {
					this.resetOpen = false;
				},
				closeAll: function () {
					this.createOpen = false;
					this.resetOpen = false;
				},
				resetAction: function () {
					return "/users/" + this.resetUserId + "/password";
				},
				onCreateAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.createOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				onResetAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.resetOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				submitReset: function (e) {
					const form = e.currentTarget;
					const userId = this.resetUserId;
					const email = this.resetEmail;
					const newPassword = form && form.elements && form.elements.new_password ? form.elements.new_password.value : "";
					window.smartConfirm({
						title: "Confirm Password Reset",
						message: "Reset password for " + email + "? All active sessions for this user will be signed out immediately.",
						confirmLabel: "Reset Password",
						tone: "danger",
						onConfirm: function () {
							window.htmx.ajax("POST", "/users/" + userId + "/password", {
								source: form,
								values: { new_password: newPassword },
								swap: "none",
							});
						},
					});
				},
			};
		});

		Alpine.data("productsPage", function () {
			return {
				createOpen: false,
				editOpen: false,
				stockOpen: false,
				continuousScan: true,
				createSkuPrefill: "",
				editProduct: {
					id: 0,
					sku: "",
					name: "",
					category: "",
					supplier_id: "",
					location_id: "",
					reorder_point: 0,
					lead_time_days: 7,
					unit_cost: "0.00",
					selling_price: "0.00",
				},
				stockTarget: {
					id: 0,
					sku: "",
					name: "",
					current_qty: 0,
					movement_type: "IN",
				},
				openCreate: function () {
					this.createSkuPrefill = "";
					this.createOpen = true;
				},
				openCreateWithScannedSku: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.createSkuPrefill = ds.sku || "";
					this.createOpen = true;
				},
				closeCreate: function () {
					this.createOpen = false;
				},
				closeEdit: function () {
					this.editOpen = false;
				},
				closeStock: function () {
					this.stockOpen = false;
				},
				closeAll: function () {
					this.createOpen = false;
					this.editOpen = false;
					this.stockOpen = false;
				},
				openEditFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.editProduct = {
						id: ds.id || 0,
						sku: ds.sku || "",
						name: ds.name || "",
						category: ds.category || "",
						supplier_id: ds.supplierId || "",
						location_id: ds.locationId || "",
						reorder_point: ds.reorderPoint || 0,
						lead_time_days: ds.leadTimeDays || 0,
						unit_cost: ds.unitCost || "0.00",
						selling_price: ds.sellingPrice || "0.00",
					};
					this.editOpen = true;
				},
				openStockFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.stockTarget = {
						id: ds.id || 0,
						sku: ds.sku || "",
						name: ds.name || "",
						current_qty: ds.currentQty || 0,
						movement_type: ds.defaultMovement || "IN",
					};
					this.stockOpen = true;
				},
				editProductAction: function () {
					return "/products/" + this.editProduct.id;
				},
				stockAction: function () {
					return "/products/" + this.stockTarget.id + "/stock";
				},
				isPositiveQtyMode: function () {
					return this.stockTarget.movement_type !== "ADJUSTMENT";
				},
				isSignedDeltaMode: function () {
					return this.stockTarget.movement_type === "ADJUSTMENT";
				},
				stockQtyMin: function () {
					return this.stockTarget.movement_type === "ADJUSTMENT" ? null : 1;
				},
				onCreateAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.createOpen = false;
						this.createSkuPrefill = "";
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				onEditAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.editOpen = false;
					}
				},
				onStockAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.stockOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
						this.stockTarget.movement_type = "IN";
						if (this.continuousScan) {
							this.focusScannerInput(true);
						}
					}
				},
				submitEdit: function (e) {
					const form = e.currentTarget;
					const prod = this.editProduct;
					window.smartConfirm({
						title: "Confirm Product Update",
						message: "Save metadata changes for " + prod.sku + " (" + prod.name + ")?",
						confirmLabel: "Save Changes",
						tone: "primary",
						onConfirm: function () {
							window.htmx.ajax("POST", "/products/" + prod.id, {
								source: form,
								swap: "none",
							});
						},
					});
				},
				submitStock: function (e) {
					const form = e.currentTarget;
					const target = this.stockTarget;
					const qty = form && form.elements && form.elements.quantity ? form.elements.quantity.value : "";
					window.smartConfirm({
						title: "Confirm Stock Movement",
						message:
							"Record " +
							target.movement_type +
							" of " +
							qty +
							" unit(s) for " +
							target.sku +
							"? This entry will be appended to the permanent stock ledger.",
						confirmLabel: "Record Movement",
						tone: "warning",
						onConfirm: function () {
							window.htmx.ajax("POST", "/products/" + target.id + "/stock", {
								source: form,
								swap: "none",
							});
						},
					});
				},
				focusScannerShortcut: function (e) {
					if (!e) return;
					const isAltS = e.altKey && (e.key === "s" || e.key === "S");
					const isSlash = !e.ctrlKey && !e.metaKey && !e.altKey && e.key === "/" && !isEditableTarget(e.target);
					if (!isAltS && !isSlash) return;
					if (this.createOpen || this.editOpen || this.stockOpen) return;
					e.preventDefault();
					this.focusScannerInput(true);
				},
				focusScannerBtn: function () {
					this.focusScannerInput(true);
				},
				focusScannerInput: function (selectAll) {
					const input = document.getElementById("barcode-scanner-input");
					if (!input) return;
					input.focus();
					if (selectAll && typeof input.select === "function") {
						input.select();
					}
				},
				clearScannerResult: function () {
					const slot = document.getElementById("scanner-result-slot");
					if (slot) slot.innerHTML = "";
					const input = document.getElementById("barcode-scanner-input");
					if (input) {
						input.value = "";
						input.focus();
					}
				},
				onScannerLookupDone: function () {
					const qtyInput = document.getElementById("scanner-quick-qty");
					if (qtyInput) {
						qtyInput.focus();
						if (typeof qtyInput.select === "function") qtyInput.select();
						return;
					}
					this.focusScannerInput(true);
				},
			};
		});

		Alpine.data("scannerQuickStock", function () {
			return {
				movementType: "OUT",
				isPositiveQtyMode: function () {
					return this.movementType !== "ADJUSTMENT";
				},
				isSignedDeltaMode: function () {
					return this.movementType === "ADJUSTMENT";
				},
				qtyMin: function () {
					return this.movementType === "ADJUSTMENT" ? null : 1;
				},
				setIn: function () {
					this.movementType = "IN";
				},
				setOut: function () {
					this.movementType = "OUT";
				},
				setAdj: function () {
					this.movementType = "ADJUSTMENT";
				},
				inTabClass: function () {
					return this.movementType === "IN"
						? "border-emerald-600 bg-emerald-600 text-white"
						: "border-slate-300 bg-white text-slate-700 hover:bg-slate-50";
				},
				outTabClass: function () {
					return this.movementType === "OUT"
						? "border-orange-500 bg-orange-500 text-white"
						: "border-slate-300 bg-white text-slate-700 hover:bg-slate-50";
				},
				adjTabClass: function () {
					return this.movementType === "ADJUSTMENT"
						? "border-sky-600 bg-sky-600 text-white"
						: "border-slate-300 bg-white text-slate-700 hover:bg-slate-50";
				},
				submitQuickStock: function (e) {
					const form = e.currentTarget;
					const ds = (form && form.dataset) || {};
					const prodId = ds.productId;
					const sku = ds.sku || "";
					const qty = form && form.elements && form.elements.quantity ? form.elements.quantity.value : "";
					const mType = this.movementType;
					window.smartConfirm({
						title: "Confirm Scanned Stock Movement",
						message:
							"Record " +
							mType +
							" of " +
							qty +
							" unit(s) for scanned SKU " +
							sku +
							"? This entry will be appended to the permanent stock ledger.",
						confirmLabel: "Record " + mType,
						tone: "warning",
						onConfirm: function () {
							window.htmx.ajax("POST", "/products/" + prodId + "/stock", {
								source: form,
								swap: "none",
							});
						},
					});
				},
				onQuickStockDone: function (e) {
					if (!e || !e.detail || !e.detail.successful) return;
					const form = e.currentTarget;
					const ds = (form && form.dataset) || {};
					const sku = ds.sku || "";
					const scannerInput = document.getElementById("barcode-scanner-input");
					const continuousCheckbox = document.getElementById("continuous-scan-toggle");
					const continuous = !continuousCheckbox || continuousCheckbox.checked;

					if (continuous && scannerInput) {
						const slot = document.getElementById("scanner-result-slot");
						if (slot) slot.innerHTML = "";
						scannerInput.value = "";
						scannerInput.focus();
					} else if (sku) {
						window.htmx.ajax("GET", "/scanner/lookup?sku=" + encodeURIComponent(sku), {
							target: "#scanner-result-slot",
							swap: "innerHTML",
						});
					}
				},
			};
		});

		Alpine.data("suppliersPage", function () {
			return {
				createOpen: false,
				editOpen: false,
				editSupplier: {
					id: 0,
					name: "",
					contact_email: "",
					default_lead_time_days: 7,
				},
				openCreate: function () {
					this.createOpen = true;
				},
				closeCreate: function () {
					this.createOpen = false;
				},
				closeEdit: function () {
					this.editOpen = false;
				},
				closeAll: function () {
					this.createOpen = false;
					this.editOpen = false;
				},
				openEditFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.editSupplier = {
						id: ds.id || 0,
						name: ds.name || "",
						contact_email: ds.contactEmail || "",
						default_lead_time_days: ds.leadTime || 0,
					};
					this.editOpen = true;
				},
				editSupplierAction: function () {
					return "/suppliers/" + this.editSupplier.id;
				},
				onCreateAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.createOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				onEditAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.editOpen = false;
					}
				},
				submitEdit: function (e) {
					const form = e.currentTarget;
					const sup = this.editSupplier;
					window.smartConfirm({
						title: "Confirm Supplier Update",
						message: "Save changes to supplier " + sup.name + "?",
						confirmLabel: "Save Changes",
						tone: "primary",
						onConfirm: function () {
							window.htmx.ajax("POST", "/suppliers/" + sup.id, {
								source: form,
								target: "#suppliers-table-wrapper",
								swap: "outerHTML",
							});
						},
					});
				},
			};
		});

		Alpine.data("locationsPage", function () {
			return {
				createOpen: false,
				editOpen: false,
				editLocation: {
					id: 0,
					code: "",
					name: "",
					zone: "",
				},
				openCreate: function () {
					this.createOpen = true;
				},
				closeCreate: function () {
					this.createOpen = false;
				},
				closeEdit: function () {
					this.editOpen = false;
				},
				closeAll: function () {
					this.createOpen = false;
					this.editOpen = false;
				},
				openEditFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.editLocation = {
						id: ds.id || 0,
						code: ds.code || "",
						name: ds.name || "",
						zone: ds.zone || "",
					};
					this.editOpen = true;
				},
				editLocationAction: function () {
					return "/locations/" + this.editLocation.id;
				},
				onCreateAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.createOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				onEditAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.editOpen = false;
					}
				},
				submitEdit: function (e) {
					const form = e.currentTarget;
					const loc = this.editLocation;
					window.smartConfirm({
						title: "Confirm Location Update",
						message: "Save changes to location " + loc.code + " (" + loc.name + ")?",
						confirmLabel: "Save Changes",
						tone: "primary",
						onConfirm: function () {
							window.htmx.ajax("POST", "/locations/" + loc.id, {
								source: form,
								target: "#locations-table-wrapper",
								swap: "outerHTML",
							});
						},
					});
				},
			};
		});

		Alpine.data("ledgerPage", function () {
			return {
				voidOpen: false,
				voidTarget: {
					id: 0,
					sku: "",
					type: "",
					delta: "",
					reason: "",
				},
				openVoidFromDataset: function (e) {
					const ds = (e && e.currentTarget && e.currentTarget.dataset) || {};
					this.voidTarget = {
						id: ds.id || 0,
						sku: ds.sku || "",
						type: ds.type || "",
						delta: ds.delta || "",
						reason: ds.reason || "",
					};
					this.voidOpen = true;
				},
				closeVoid: function () {
					this.voidOpen = false;
				},
				voidIdLabel: function () {
					return "#" + this.voidTarget.id;
				},
				voidAction: function () {
					return "/ledger/" + this.voidTarget.id + "/void";
				},
				onVoidAfterRequest: function (e) {
					if (e && e.detail && e.detail.successful) {
						this.voidOpen = false;
						if (e.currentTarget && typeof e.currentTarget.reset === "function") {
							e.currentTarget.reset();
						}
					}
				},
				submitVoid: function (e) {
					const form = e.currentTarget;
					const vt = this.voidTarget;
					window.smartConfirm({
						title: "Confirm Permanent Movement Void",
						message:
							"Void movement #" +
							vt.id +
							" (" +
							vt.sku +
							" " +
							vt.type +
							" " +
							vt.delta +
							")? A compensating VOID entry will be permanently recorded.",
						confirmLabel: "Confirm Void",
						tone: "danger",
						onConfirm: function () {
							window.htmx.ajax("POST", "/ledger/" + vt.id + "/void", {
								source: form,
								swap: "none",
							});
						},
					});
				},
			};
		});
	});
})();
