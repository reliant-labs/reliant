package expo.modules.navigationrail

import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.view.ContextThemeWrapper
import android.view.Menu
import com.google.android.material.navigation.NavigationBarView
import com.google.android.material.navigationrail.NavigationRailView
import expo.modules.kotlin.AppContext
import expo.modules.kotlin.modules.Module
import expo.modules.kotlin.modules.ModuleDefinition
import expo.modules.kotlin.records.Field
import expo.modules.kotlin.records.Record
import expo.modules.kotlin.viewevent.EventDispatcher
import expo.modules.kotlin.views.ExpoView

class RailItem : Record {
  @Field val id: String = ""
  @Field val label: String = ""
}

class RailColors : Record {
  @Field val background: String = "#FFFFFF"
  @Field val indicator: String = "#E6EDFA"
  @Field val active: String = "#135CC5"
  @Field val inactive: String = "#62646E"
}

private val icons = mapOf(
  "agents" to R.drawable.rail_agents,
  "observe" to R.drawable.rail_observe,
  "insights" to R.drawable.rail_insights,
  "more" to R.drawable.rail_more
)

class NavigationRailModule : Module() {
  override fun definition() = ModuleDefinition {
    Name("ReliantNavigationRail")

    View(NavigationRailHost::class) {
      Events("onSelect")
      Prop("items") { view: NavigationRailHost, items: List<RailItem> -> view.items = items }
      Prop("selected") { view: NavigationRailHost, id: String -> view.selected = id }
      Prop("dark") { view: NavigationRailHost, dark: Boolean -> view.dark = dark }
      Prop("colors") { view: NavigationRailHost, colors: RailColors -> view.colors = colors }
      OnViewDidUpdateProps { view: NavigationRailHost -> view.apply() }
    }
  }
}

class NavigationRailHost(context: Context, appContext: AppContext) : ExpoView(context, appContext) {
  private val onSelect by EventDispatcher()
  var items: List<RailItem> = emptyList()
  var selected: String = ""
  var dark = false
  var colors = RailColors()

  private var rail: NavigationRailView? = null
  private var built: Pair<Boolean, List<String>>? = null
  private var applying = false

  fun apply() {
    // A Material theme fixes its light or dark attributes at inflation.
    val key = dark to items.map { "${it.id}:${it.label}" }
    val view = if (built == key) rail!! else build().also { built = key }
    view.setBackgroundColor(Color.parseColor(colors.background))
    val tint = ColorStateList(
      arrayOf(intArrayOf(android.R.attr.state_checked), intArrayOf()),
      intArrayOf(Color.parseColor(colors.active), Color.parseColor(colors.inactive))
    )
    view.itemIconTintList = tint
    view.itemTextColor = tint
    view.itemActiveIndicatorColor = ColorStateList.valueOf(Color.parseColor(colors.indicator))
    val index = items.indexOfFirst { it.id == selected }
    if (index >= 0) {
      applying = true
      view.selectedItemId = index + 1
      applying = false
    }
    requestLayout()
  }

  private fun build(): NavigationRailView {
    rail?.let { removeView(it) }
    val theme = if (dark) {
      com.google.android.material.R.style.Theme_Material3_Dark_NoActionBar
    } else {
      com.google.android.material.R.style.Theme_Material3_Light_NoActionBar
    }
    val view = NavigationRailView(ContextThemeWrapper(context, theme))
    view.labelVisibilityMode = NavigationBarView.LABEL_VISIBILITY_LABELED
    items.forEachIndexed { index, item ->
      view.menu.add(Menu.NONE, index + 1, index, item.label).setIcon(icons[item.id] ?: 0)
    }
    view.setOnItemSelectedListener { menuItem ->
      if (!applying) {
        items.getOrNull(menuItem.itemId - 1)?.let { onSelect(mapOf("id" to it.id)) }
      }
      true
    }
    addView(view, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.MATCH_PARENT))
    rail = view
    return view
  }

  // React Native does not run a native child's layout after mount.
  override fun requestLayout() {
    super.requestLayout()
    post {
      measure(
        MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY),
        MeasureSpec.makeMeasureSpec(height, MeasureSpec.EXACTLY)
      )
      layout(left, top, right, bottom)
    }
  }
}
